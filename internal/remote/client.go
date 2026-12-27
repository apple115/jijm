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
	"jijm/internal/core"
	"jijm/internal/model"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	defaultClientConnectTimeout   = 5 * time.Second
	defaultClientHandshakeTimeout = 5 * time.Second
	defaultClientRequestTimeout   = 10 * time.Second

	clientEventBuffer = 256
)

var (
	ErrCertificatePin = model.ErrCertificatePin

	ErrHandshake = model.ErrHandshake

	ErrClientClosed = model.ErrClientClosed
)

type ClientConfig = core.ClientConfig

type Dialer = core.Dialer

type Event = model.RemoteEvent

type ProtocolError = model.ProtocolError

type callResult struct {
	result json.RawMessage
	err    error
}

type ServerHello = model.ServerHello

type Client struct {
	cfg    ClientConfig
	stream StreamConn
	codec  frameCoder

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

	quicConn *quic.Conn

	serverStreams bool
}

func Dial(ctx context.Context, cfg ClientConfig) (*Client, error) {
	return dial(ctx, cfg, streamOwnsConn)
}

type streamOwner bool

const (
	streamOwnsConn  streamOwner = true
	streamInTransit streamOwner = false
)

func dial(ctx context.Context, cfg ClientConfig, owner streamOwner) (*Client, error) {
	cfg = clientConfigWithDefaults(cfg)
	if err := validateClientConfig(cfg); err != nil {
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

func clientConfigWithDefaults(c ClientConfig) ClientConfig {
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

func validateClientConfig(c ClientConfig) error {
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

		_ = stream.Close()
		if quicStream, ok := stream.(*quicClientStream); ok {
			_ = quicStream.conn.CloseWithError(0, "")
		}
		return nil, err
	}
	return client, nil
}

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
		EnableDatagrams:      true,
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

type quicClientStream struct {
	conn   *quic.Conn
	stream *quic.Stream

	ownsConn atomic.Bool
}

func (s *quicClientStream) Read(p []byte) (int, error)  { return s.stream.Read(p) }
func (s *quicClientStream) Write(p []byte) (int, error) { return s.stream.Write(p) }

func (s *quicClientStream) Close() error {
	if !s.ownsConn.Load() {

		s.stream.CancelRead(streamCancelCode)
		s.stream.CancelWrite(streamCancelCode)
		return nil
	}
	err := s.stream.Close()
	_ = s.conn.CloseWithError(0, "")
	return err
}

const streamCancelCode = quic.StreamErrorCode(1)

func (s *quicClientStream) SetReadDeadline(t time.Time) error {
	return s.stream.SetReadDeadline(t)
}

func (s *quicClientStream) SetWriteDeadline(t time.Time) error {
	return s.stream.SetWriteDeadline(t)
}

func (c *Client) Events() <-chan Event { return c.events }

func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loopErr
}

func (c *Client) Hello() (ServerHello, bool) {
	if c == nil {
		return ServerHello{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hello, c.helloSeen
}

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

func (c *Client) Close() error {
	c.mu.Lock()
	c.intentional = true
	c.mu.Unlock()
	_ = c.stream.Close()
	return nil
}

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

func (c *Client) emit(ev Event) {
	select {
	case c.events <- ev:
	default:
	}
}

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
