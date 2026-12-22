package remote

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// Client-side defaults. They match the phone's timeouts: a direct LAN dial
// normally finishes in milliseconds, and a request that waits longer than
// ten seconds is a request the desktop should retry.
const (
	defaultClientConnectTimeout   = 5 * time.Second
	defaultClientHandshakeTimeout = 5 * time.Second
	defaultClientRequestTimeout   = 10 * time.Second

	clientEventBuffer = 256
)

var (
	// ErrCertificatePin means the host presented a certificate whose
	// SHA-256 fingerprint differs from the pairing's.
	ErrCertificatePin = errors.New("remote: certificate fingerprint mismatch")
	// ErrHandshake covers every post-TLS hello/welcome failure: an unknown
	// device, a wrong PSK, a malformed welcome or a replayed nonce.
	ErrHandshake = errors.New("remote: handshake failed")
	// ErrClientClosed is returned to calls waiting when the client is closed
	// intentionally.
	ErrClientClosed = errors.New("remote: client closed")
)

// ClientConfig configures a desktop-side client connection to a remote jijm
// host. The fields mirror the pairing link: Addrs are the transport addresses
// (host:port), CertFingerprint is the lowercase hex SHA-256 digest the pairing
// carries, and DeviceID/PSK name the paired device.
type ClientConfig struct {
	// Addrs are the candidate host:port addresses, tried in order until one
	// completes both the QUIC and the PSK handshake.
	Addrs []string
	// CertFingerprint pins the host certificate. It uses the same lowercase
	// hex SHA-256 form as Pairing.CertFingerprint.
	CertFingerprint string
	// DeviceID and DeviceName identify this client to the host.
	DeviceID   string
	DeviceName string
	// PSK is the 32-byte pairing secret.
	PSK []byte
	// Local marks a same-user Unix socket connection. A local client has no
	// certificate and no PSK: the host authenticates the socket's peer uid.
	// Addrs names the socket path.
	Local bool
	// ConnectTimeout bounds one candidate's QUIC dial. Zero uses 5s.
	ConnectTimeout time.Duration
	// HandshakeTimeout bounds writing hello and reading welcome. Zero uses 5s.
	HandshakeTimeout time.Duration
	// RequestTimeout bounds one Call from seal to response. Zero uses 10s.
	RequestTimeout time.Duration
	// Dialer opens one candidate address. Nil dials QUIC directly with TLS
	// pinned to CertFingerprint; tests inject a stream instead.
	Dialer Dialer
}

// Dialer opens the byte stream for one candidate address. The fingerprint is
// the pairing's certificate digest, already lowercased. The returned stream
// carries the handshake and frame protocol; Close must tear down the whole
// transport, not only one direction.
type Dialer func(ctx context.Context, addr, fingerprint string) (StreamConn, error)

// Event is one server-pushed message. Data is the event's JSON payload;
// Binary is set for binary events such as computer.frame, where Data holds
// the JSON header and Binary the raw picture bytes.
type Event struct {
	Name   string
	Data   json.RawMessage
	Binary []byte
}

// ProtocolError is an error response from the host, carrying the wire code
// the phone uses (bad_request, unknown_chat, workspace_mismatch, ...).
type ProtocolError struct {
	Code    string
	Message string
}

// ErrorCode names the wire code, so a host implementation can map a shared
// sentinel back without importing this package.
func (e *ProtocolError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return "remote: protocol error"
	}
	if e.Message == "" {
		return "remote: " + e.Code
	}
	return fmt.Sprintf("remote: %s: %s", e.Code, e.Message)
}

// CallResult is the outcome delivered to one waiting call.
type callResult struct {
	result json.RawMessage
	err    error
}

// ServerHello is what the host announced in its hello event. HostAPI and
// Domains are the host interface contract: a host that predates them leaves
// both zero, which the client reads as "older than this build requires".
type ServerHello struct {
	ServerVersion string `json:"server_version"`
	HostAPI       int    `json:"host_api"`
	Domains       uint32 `json:"domains"`
	ChatRestart   *bool  `json:"chat_restart"`
	// SyncEpoch identifies the host process. A client echoes it with a cached
	// chat version to resume with a delta; a different epoch means the host
	// restarted and the version numbering no longer applies.
	SyncEpoch  string                `json:"sync_epoch"`
	ScreenCast *ScreenCastCapability `json:"screen_cast,omitempty"`
}

// Client is an authenticated connection to a remote jijm host. Call is safe
// for concurrent use; every call gets its own request id and response. The
// frame loop owns reading; Done and Err report why it stopped.
type Client struct {
	cfg    ClientConfig
	stream StreamConn
	codec  frameCoder

	// sendMu covers Seal and the frame write together, so frame nonce order
	// equals wire order even when callers race.
	sendMu sync.Mutex

	mu          sync.Mutex
	nextID      int64
	pending     map[int64]chan callResult
	closed      bool
	intentional bool
	loopErr     error
	hello       ServerHello
	helloSeen   bool

	events    chan Event
	done      chan struct{}
	closeOnce sync.Once

	// quicConn is the QUIC connection this client's stream rides, or nil when
	// the transport is not the built-in QUIC dialer. A Transport reads it to
	// open its next logical connection on the same connection.
	quicConn *quic.Conn
	// serverStreams is the host's answer to "may I open another stream on this
	// connection": the welcome's capability bit. False means an older host,
	// and the caller must dial its own connection.
	serverStreams bool
}

// Dial connects to the first candidate address that completes the QUIC dial
// and the PSK hello/welcome exchange. A failed candidate is closed and the
// next one tried; the returned error joins every attempt.
func Dial(ctx context.Context, cfg ClientConfig) (*Client, error) {
	return dial(ctx, cfg, streamOwnsConn)
}

// streamOwner says who closes the QUIC connection a stream rides on. A plain
// Dial owns it: closing the Client tears the connection down, which is what
// every caller expects of a connection that carries one protocol stream. A
// Transport owns it instead, so closing one logical connection only cancels
// that stream and the sibling keeps working.
type streamOwner bool

const (
	streamOwnsConn  streamOwner = true
	streamInTransit streamOwner = false
)

func dial(ctx context.Context, cfg ClientConfig, owner streamOwner) (*Client, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var attempts []error
	for _, addr := range cfg.Addrs {
		if err := ctx.Err(); err != nil {
			if len(attempts) == 0 {
				return nil, err
			}
			return nil, fmt.Errorf("remote: connect: %w", errors.Join(attempts...))
		}
		client, err := dialCandidate(ctx, cfg, addr, owner)
		if err == nil {
			return client, nil
		}
		attempts = append(attempts, fmt.Errorf("%s: %w", addr, err))
	}
	return nil, fmt.Errorf("remote: connect: %w", errors.Join(attempts...))
}

func (c ClientConfig) withDefaults() ClientConfig {
	if c.ConnectTimeout <= 0 {
		c.ConnectTimeout = defaultClientConnectTimeout
	}
	if c.HandshakeTimeout <= 0 {
		c.HandshakeTimeout = defaultClientHandshakeTimeout
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = defaultClientRequestTimeout
	}
	if c.Dialer == nil {
		if c.Local {
			c.Dialer = dialUnix
		} else {
			c.Dialer = dialQUIC
		}
	}
	c.CertFingerprint = strings.ToLower(strings.TrimSpace(c.CertFingerprint))
	return c
}

func (c ClientConfig) validate() error {
	if len(c.Addrs) == 0 {
		return errors.New("remote: client has no candidate addresses")
	}
	for _, addr := range c.Addrs {
		if strings.TrimSpace(addr) == "" {
			return errors.New("remote: client has an empty candidate address")
		}
	}
	if c.DeviceID == "" {
		return errors.New("remote: client has no device id")
	}
	if c.Local {
		return nil
	}
	if !validFingerprint(c.CertFingerprint) {
		return errors.New("remote: client fingerprint is not a sha-256 hex digest")
	}
	if len(c.PSK) != PSKSize {
		return fmt.Errorf("remote: client psk is %d bytes, want %d", len(c.PSK), PSKSize)
	}
	return nil
}

// dialCandidate performs the QUIC dial and the plaintext hello/welcome
// handshake for one address, then starts the frame loop.
func dialCandidate(ctx context.Context, cfg ClientConfig, addr string, owner streamOwner) (*Client, error) {
	dialCtx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout)
	defer cancel()
	stream, err := cfg.Dialer(dialCtx, addr, cfg.CertFingerprint)
	if err != nil {
		return nil, err
	}
	if quic, ok := stream.(*quicClientStream); ok {
		quic.ownsConn.Store(bool(owner))
	}
	client, err := handshakeStream(stream, cfg)
	if err != nil {
		// A rejected handshake must not leave the stream (or the connection it
		// owns) open behind a failed candidate. A stream still in transit does
		// not own its connection yet, so close that connection explicitly: the
		// transport never published it and no sibling stream can exist yet.
		_ = stream.Close()
		if quicStream, ok := stream.(*quicClientStream); ok {
			_ = quicStream.conn.CloseWithError(0, "")
		}
		return nil, err
	}
	return client, nil
}

// handshakeStream runs the plaintext hello/welcome exchange with the host's
// PSK proof on an already-open byte stream, then starts the frame loop. It is
// the same exchange for a fresh QUIC connection's first stream and for a
// second stream a Transport opened on an existing connection.
func handshakeStream(stream StreamConn, cfg ClientConfig) (*Client, error) {
	if cfg.Local {
		return handshakeLocalStream(stream, cfg)
	}
	cNonce, err := randomToken(32)
	if err != nil {
		return nil, fmt.Errorf("%w: client nonce: %v", ErrHandshake, err)
	}
	ephKey, err := NewEphemeralKey()
	if err != nil {
		return nil, fmt.Errorf("%w: client ephemeral key: %v", ErrHandshake, err)
	}
	clientEph := EphemeralPublicText(ephKey)
	hello, err := json.Marshal(helloMessage{
		T:          "hello",
		V:          ProtocolVersion,
		HV:         HandshakeVersion,
		DeviceID:   cfg.DeviceID,
		DeviceName: cfg.DeviceName,
		CNonce:     cNonce,
		Eph:        clientEph,
		Proof:      base64.RawURLEncoding.EncodeToString(HelloProof(cfg.PSK, HandshakeVersion, cfg.DeviceID, cNonce, clientEph)),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: encode hello: %v", ErrHandshake, err)
	}
	deadline := time.Now().Add(cfg.HandshakeTimeout)
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(hello, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		return nil, fmt.Errorf("%w: write hello: %v", ErrHandshake, err)
	}

	_ = stream.SetReadDeadline(deadline)
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		return nil, fmt.Errorf("%w: read welcome: %v", ErrHandshake, err)
	}
	var welcome welcomeMessage
	if err := json.Unmarshal(line, &welcome); err != nil {
		return nil, fmt.Errorf("%w: decode welcome: %v", ErrHandshake, err)
	}
	if welcome.T != "welcome" || welcome.V != ProtocolVersion {
		return nil, fmt.Errorf("%w: unexpected welcome", ErrHandshake)
	}
	if welcome.Error != "" {
		return nil, fmt.Errorf("%w: host refused the handshake: %s", ErrHandshake, welcome.Error)
	}
	if welcome.HV != HandshakeVersion {
		return nil, fmt.Errorf("%w: host handshake version %d, want %d", ErrHandshake, welcome.HV, HandshakeVersion)
	}
	if welcome.SNonce == "" || welcome.Eph == "" {
		return nil, fmt.Errorf("%w: incomplete welcome", ErrHandshake)
	}
	serverPub, err := ParseEphemeralPublic(welcome.Eph)
	if err != nil {
		return nil, fmt.Errorf("%w: server ephemeral key: %v", ErrHandshake, err)
	}
	proof, err := base64.RawURLEncoding.DecodeString(welcome.Proof)
	if err != nil || len(proof) != sha256.Size {
		return nil, fmt.Errorf("%w: malformed welcome proof", ErrHandshake)
	}
	if !hmac.Equal(proof, WelcomeProof(cfg.PSK, HandshakeVersion, cfg.DeviceID, cNonce, welcome.SNonce, clientEph, welcome.Eph)) {
		return nil, fmt.Errorf("%w: welcome proof does not verify", ErrHandshake)
	}
	shared, err := SharedSecret(ephKey, serverPub)
	if err != nil {
		return nil, fmt.Errorf("%w: shared secret: %v", ErrHandshake, err)
	}

	c2s, s2c := SessionKeys(cfg.PSK, HandshakeVersion, cfg.DeviceID, cNonce, welcome.SNonce, clientEph, welcome.Eph, shared)
	client := &Client{
		cfg:           cfg,
		stream:        stream,
		codec:         NewFrameCodec(c2s, s2c),
		pending:       map[int64]chan callResult{},
		events:        make(chan Event, clientEventBuffer),
		done:          make(chan struct{}),
		serverStreams: welcome.Streams,
	}
	if quic, ok := stream.(*quicClientStream); ok {
		client.quicConn = quic.conn
	}
	go client.readLoop()
	return client, nil
}

// dialQUIC is the default Dialer: QUIC with TLS 1.3 pinned to the pairing
// fingerprint, carrying the protocol on one client-opened stream.
func dialQUIC(ctx context.Context, addr, fingerprint string) (StreamConn, error) {
	var pinFailed atomic.Bool
	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{ALPN},
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("remote: server sent no certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			if !strings.EqualFold(hex.EncodeToString(sum[:]), fingerprint) {
				pinFailed.Store(true)
				return ErrCertificatePin
			}
			return nil
		},
	}
	handshakeTimeout := defaultClientConnectTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			handshakeTimeout = remaining
		}
	}
	conn, err := quic.DialAddr(ctx, addr, tlsConfig, &quic.Config{
		HandshakeIdleTimeout: handshakeTimeout,
		MaxIdleTimeout:       120 * time.Second,
		KeepAlivePeriod:      10 * time.Second,
	})
	if err != nil {
		if pinFailed.Load() {
			return nil, fmt.Errorf("%w: %v", ErrCertificatePin, err)
		}
		return nil, err
	}
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		_ = conn.CloseWithError(0, "")
		return nil, fmt.Errorf("remote: open stream: %w", err)
	}
	return &quicClientStream{conn: conn, stream: stream}, nil
}

// quicClientStream makes one QUIC stream behave like a closable byte stream.
// ownsConn says whether this stream is the only reason the QUIC connection
// exists: a plain Dial owns it and closing tears the connection down, while a
// stream a Transport opened only cancels itself so its sibling keeps running.
type quicClientStream struct {
	conn   *quic.Conn
	stream *quic.Stream
	// ownsConn is set before the frame loop starts and may be flipped once by a
	// Transport after the welcome. It is atomic because Close runs on the frame
	// loop, which can stop before the flip is observed.
	ownsConn atomic.Bool
}

func (s *quicClientStream) Read(p []byte) (int, error)  { return s.stream.Read(p) }
func (s *quicClientStream) Write(p []byte) (int, error) { return s.stream.Write(p) }

func (s *quicClientStream) Close() error {
	if !s.ownsConn.Load() {
		// Cancel both directions: the peer's read loop ends now instead of
		// waiting for a final size, and the connection stays up for the other
		// stream. Closing only the send side would leave the server's reads
		// pending until the connection idles out.
		s.stream.CancelRead(streamCancelCode)
		s.stream.CancelWrite(streamCancelCode)
		return nil
	}
	err := s.stream.Close()
	_ = s.conn.CloseWithError(0, "")
	return err
}

// streamCancelCode is the application error code a cancelled logical
// connection reports to its peer. Any non-zero value ends the stream; the
// number itself carries no meaning.
const streamCancelCode = quic.StreamErrorCode(1)

func (s *quicClientStream) SetReadDeadline(t time.Time) error {
	return s.stream.SetReadDeadline(t)
}

func (s *quicClientStream) SetWriteDeadline(t time.Time) error {
	return s.stream.SetWriteDeadline(t)
}

// Events returns the server-pushed events. The channel closes when the frame
// loop stops. A consumer that falls more than 256 events behind loses the
// newest ones rather than stalling response handling.
func (c *Client) Events() <-chan Event { return c.events }

// Done closes when the frame loop stops, whether by Close or by a connection
// failure.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err reports why the frame loop stopped. It is nil while the loop runs and
// after an intentional Close; it is the transport error after a failure.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loopErr
}

// Hello is the last hello event's host contract, and whether one arrived.
// Panels read it to decide a single upgrade prompt and one disabled state per
// domain, without probing methods.
func (c *Client) Hello() (ServerHello, bool) {
	if c == nil {
		return ServerHello{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hello, c.helloSeen
}

// Call sends one id-tagged request and decodes its response into result. It
// is safe for concurrent callers. params may be nil; result may be nil when
// the caller ignores the response. The configured RequestTimeout (and the
// caller's ctx, whichever comes first) bounds the wait.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := c.cfg.RequestTimeout
	if timeout <= 0 {
		timeout = defaultClientRequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var rawParams json.RawMessage
	if params != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("remote: %s: encode params: %w", method, err)
		}
		rawParams = encoded
	}

	c.mu.Lock()
	if c.closed {
		err := c.loopErr
		if err == nil {
			err = ErrClientClosed
		}
		c.mu.Unlock()
		return err
	}
	c.nextID++
	id := c.nextID
	replies := make(chan callResult, 1)
	c.pending[id] = replies
	c.mu.Unlock()
	defer c.forget(id)

	payload, err := json.Marshal(request{ID: id, Method: method, Params: rawParams})
	if err != nil {
		return fmt.Errorf("remote: %s: encode request: %w", method, err)
	}

	c.sendMu.Lock()
	frame := c.codec.Seal(DirectionC2S, payload)
	if frame == nil {
		c.sendMu.Unlock()
		return fmt.Errorf("remote: %s: frame exceeds the 1 MiB limit", method)
	}
	_ = c.stream.SetWriteDeadline(time.Now().Add(timeout))
	_, writeErr := c.stream.Write(frame)
	_ = c.stream.SetWriteDeadline(time.Time{})
	c.sendMu.Unlock()
	if writeErr != nil {
		// The frame loop cannot trust this transport any more; closing it
		// makes the loop exit and fails every other pending call.
		_ = c.stream.Close()
		return fmt.Errorf("remote: %s: write: %w", method, writeErr)
	}

	select {
	case reply := <-replies:
		if reply.err != nil {
			return reply.err
		}
		if result != nil && len(reply.result) > 0 && string(reply.result) != "null" {
			if err := json.Unmarshal(reply.result, result); err != nil {
				return fmt.Errorf("remote: %s: decode result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("remote: %s: %w", method, context.DeadlineExceeded)
		}
		return ctx.Err()
	}
}

func (c *Client) forget(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// Close tears the connection down. The frame loop notices, stops, and
// unblocks every waiting call; Err then reports nil for this intentional
// close.
func (c *Client) Close() error {
	c.mu.Lock()
	c.intentional = true
	c.mu.Unlock()
	_ = c.stream.Close()
	return nil
}

// readLoop owns all reading. It exits on any transport or authentication
// failure and reports it through Done/Err.
func (c *Client) readLoop() {
	c.finish(c.runFrames())
}

func (c *Client) runFrames() error {
	for {
		frame, err := readWireFrame(c.stream)
		if err != nil {
			return err
		}
		plaintext, err := c.codec.Open(DirectionS2C, frame)
		if err != nil {
			return err
		}
		c.dispatch(plaintext)
	}
}

// dispatch routes one plaintext frame: a binary event envelope, a pushed
// event, or the response to a pending call.
func (c *Client) dispatch(plaintext []byte) {
	if len(plaintext) > 0 && plaintext[0] == 0 {
		c.dispatchBinary(plaintext)
		return
	}
	var envelope struct {
		ID     int64           `json:"id"`
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  *protocolError  `json:"error"`
		Event  string          `json:"event"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(plaintext, &envelope); err != nil {
		return
	}
	if envelope.Event != "" {
		if envelope.Event == "hello" {
			var hello ServerHello
			if err := json.Unmarshal(envelope.Data, &hello); err == nil {
				c.mu.Lock()
				c.hello, c.helloSeen = hello, true
				c.mu.Unlock()
			}
		}
		c.emit(Event{Name: envelope.Event, Data: append(json.RawMessage(nil), envelope.Data...)})
		return
	}
	c.mu.Lock()
	replies := c.pending[envelope.ID]
	if replies != nil {
		delete(c.pending, envelope.ID)
	}
	c.mu.Unlock()
	if replies == nil {
		// A response to a call that already timed out.
		return
	}
	if envelope.OK {
		replies <- callResult{result: envelope.Result}
		return
	}
	code, message := "error", ""
	if envelope.Error != nil {
		code, message = envelope.Error.Code, envelope.Error.Message
	}
	replies <- callResult{err: &ProtocolError{Code: code, Message: message}}
}

// dispatchBinary parses the binary event shape used by computer.frame:
// a 0x00 marker, a big-endian JSON header length, the header, then the raw
// payload.
func (c *Client) dispatchBinary(plaintext []byte) {
	if len(plaintext) < 5 {
		return
	}
	size := int(binary.BigEndian.Uint32(plaintext[1:5]))
	if size > len(plaintext)-5 {
		return
	}
	var header struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(plaintext[5:5+size], &header); err != nil || header.Event == "" {
		return
	}
	payload := append([]byte(nil), plaintext[5+size:]...)
	c.emit(Event{Name: header.Event, Data: header.Data, Binary: payload})
}

// emit queues one event without ever blocking the frame loop.
func (c *Client) emit(ev Event) {
	select {
	case c.events <- ev:
	default:
	}
}

// finish records the terminal state exactly once, fails every waiting call,
// and closes Done and Events.
func (c *Client) finish(loopErr error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.intentional {
			c.loopErr = nil
		} else {
			c.loopErr = loopErr
		}
		waiting := make([]chan callResult, 0, len(c.pending))
		for id, replies := range c.pending {
			delete(c.pending, id)
			waiting = append(waiting, replies)
		}
		reason := c.loopErr
		if reason == nil {
			reason = ErrClientClosed
		}
		c.mu.Unlock()
		for _, replies := range waiting {
			replies <- callResult{err: reason}
		}
		_ = c.stream.Close()
		close(c.done)
		close(c.events)
	})
}
