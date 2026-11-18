package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// RelayClientConfig names the relay a desktop client dials when no direct
// host address answers. The phone builds the same URL from its pairing.
//
// URL is the Worker base as the desktop setting stores it
// (https://<name>.workers.dev) or its canonical wss form; a base path is
// preserved. Room is the 32-lowercase-hex id the pairing carries.
//
// PingInterval keeps an idle device socket alive; zero uses relayPingInterval
// and a negative value disables pings. ConnectTimeout bounds the WebSocket
// dial; zero uses relayDialTimeout.
type RelayClientConfig struct {
	URL            string
	Room           string
	PingInterval   time.Duration
	ConnectTimeout time.Duration
	// Link is the opaque group id every device socket of one desktop shares.
	// The relay counts a group as one of the room's device slots, so a desktop
	// that keeps a sync connection and a live chat connection uses one slot
	// instead of two. Empty opens an ungrouped socket, which is what every
	// build before this one does; the relay then counts that socket on its own.
	// Format: 1-64 characters of [0-9a-z].
	Link string
}

// RelayCandidateAddr is the synthetic Addrs entry ClientConfigWithRelay
// appends. No direct host address can collide with it, and the relay dialer
// ignores it.
const RelayCandidateAddr = "relay"

// relayClientPingTimeout bounds one WebSocket ping. A failure means the
// socket is dead, so the stream closes; it is a variable so tests can shorten
// the idle window.
var relayClientPingTimeout = relayWriteTimeout

// StreamDialer returns the Dialer seam Client uses: the address and the
// pairing certificate fingerprint are ignored, because the relay's TLS trust
// is the system chain and the host is named by the config. Each call opens
// one /v1/device WebSocket.
func (c RelayClientConfig) StreamDialer() Dialer {
	return func(ctx context.Context, _, _ string) (StreamConn, error) {
		return dialRelayClientStream(ctx, c)
	}
}

// RelayFallbackDialer serves every candidate but RelayCandidateAddr with
// direct (nil means pinned QUIC) and RelayCandidateAddr with the relay device
// socket. Client tries candidates in Addrs order, so ClientConfigWithRelay
// makes the relay the last resort.
func RelayFallbackDialer(direct Dialer, relay RelayClientConfig) Dialer {
	if direct == nil {
		direct = dialQUIC
	}
	relayDial := relay.StreamDialer()
	return func(ctx context.Context, addr, fingerprint string) (StreamConn, error) {
		if addr == RelayCandidateAddr {
			return relayDial(ctx, addr, fingerprint)
		}
		return direct(ctx, addr, fingerprint)
	}
}

// ClientConfigWithRelay returns cfg with the relay appended as its final
// candidate. Every direct address is still tried first, with the same Dialer
// cfg already had (pinned QUIC by default); only when all of them fail does
// Dial reach the relay device socket. The caller's Addrs slice is not
// modified.
func ClientConfigWithRelay(cfg ClientConfig, relay RelayClientConfig) ClientConfig {
	addrs := make([]string, 0, len(cfg.Addrs)+1)
	addrs = append(addrs, cfg.Addrs...)
	addrs = append(addrs, RelayCandidateAddr)
	cfg.Addrs = addrs
	cfg.Dialer = RelayFallbackDialer(cfg.Dialer, relay)
	return cfg
}

// ValidRelayLink reports whether link is a usable device-group id: 1-64
// characters of [0-9a-z]. The relay treats it as opaque routing metadata — it
// never parses a payload — so the format only has to be URL- and log-safe.
func ValidRelayLink(link string) bool {
	if len(link) == 0 || len(link) > 64 {
		return false
	}
	for i := 0; i < len(link); i++ {
		c := link[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') {
			continue
		}
		return false
	}
	return true
}

func (c RelayClientConfig) connectTimeout() time.Duration {
	if c.ConnectTimeout > 0 {
		return c.ConnectTimeout
	}
	return relayDialTimeout
}

// pingIntervalValue maps zero to the protocol default and a negative value to
// "no keepalive".
func (c RelayClientConfig) pingIntervalValue() time.Duration {
	switch {
	case c.PingInterval < 0:
		return 0
	case c.PingInterval == 0:
		return relayPingInterval
	default:
		return c.PingInterval
	}
}

// validateRelayClientConfig applies the phone's relay rules: a 32-hex room,
// a canonical URL with no credentials/query/fragment, and ws only for the
// loopback fixture.
func validateRelayClientConfig(cfg RelayClientConfig) error {
	if strings.TrimSpace(cfg.URL) == "" {
		return errors.New("remote: relay client has no URL")
	}
	if !ValidRelayRoom(cfg.Room) {
		return errors.New("remote: relay room must be 32 lowercase hex characters")
	}
	if cfg.Link != "" && !ValidRelayLink(cfg.Link) {
		return errors.New("remote: relay link must be 1-64 characters of [0-9a-z]")
	}
	_, err := relayClientBaseURL(cfg.URL)
	return err
}

// relayClientBaseURL canonicalizes a relay base like the phone does: https
// and wss become wss, http and ws become ws only for a loopback host, any
// other scheme is rejected, and credentials, a query or a fragment are
// refused. The returned path has no trailing slash.
func relayClientBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, errors.New("remote: relay URL is not valid")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("remote: relay URL must not carry credentials, a query or a fragment")
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		if !relayLoopbackHost(u.Hostname()) {
			return nil, fmt.Errorf("remote: relay URL scheme %q is only allowed for a loopback host", u.Scheme)
		}
		u.Scheme = "ws"
	default:
		return nil, fmt.Errorf("remote: relay URL scheme %q is not supported", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func relayLoopbackHost(host string) bool {
	switch strings.ToLower(strings.Trim(host, "[]")) {
	case "127.0.0.1", "::1", "localhost":
		return true
	default:
		return false
	}
}

// relayClientDeviceURL renders wss(s)://<relay><base>/v1/device?room=<room>.
func relayClientDeviceURL(cfg RelayClientConfig) (string, error) {
	u, err := relayClientBaseURL(cfg.URL)
	if err != nil {
		return "", err
	}
	u.Path += "/v1/device"
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	q := u.Query()
	q.Set("room", cfg.Room)
	if cfg.Link != "" {
		q.Set("link", cfg.Link)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// dialRelayClientStream opens one device WebSocket and wraps it as a
// StreamConn. websocket.Dial returns only after the TLS and HTTP upgrade, so
// a returned stream is already paired with the Worker.
func dialRelayClientStream(ctx context.Context, cfg RelayClientConfig) (StreamConn, error) {
	if err := validateRelayClientConfig(cfg); err != nil {
		return nil, err
	}
	deviceURL, err := relayClientDeviceURL(cfg)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	dialCtx, cancel := context.WithTimeout(ctx, cfg.connectTimeout())
	defer cancel()
	ws, resp, err := websocket.Dial(dialCtx, deviceURL, nil)
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("remote: relay device dial status %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("remote: relay device dial: %w", err)
	}
	ws.SetReadLimit(relayReadLimit)
	return newRelayClientStream(ws, cfg.pingIntervalValue()), nil
}

// relayClientStream adapts one device WebSocket to the byte-stream seam the
// client handshake and frame loop use. WebSocket message boundaries carry no
// protocol meaning: received messages append their bytes, and writes split
// into messages of at most relayMaxBinaryMessage.
type relayClientStream struct {
	ws           *websocket.Conn
	pingInterval time.Duration

	// ctx ends when the stream closes, so a blocked ping or write unblocks.
	ctx    context.Context
	cancel context.CancelFunc

	// writeMu serializes message writes so a frame's chunks stay contiguous.
	writeMu sync.Mutex

	mu            sync.Mutex
	buf           bytes.Buffer
	readDeadline  time.Time
	writeDeadline time.Time
	closed        bool

	notify    chan struct{}
	closeOnce sync.Once
	readDone  chan struct{}
	pingDone  chan struct{}
}

func newRelayClientStream(ws *websocket.Conn, pingInterval time.Duration) *relayClientStream {
	// The stream outlives the dial context: Dial cancels that context as soon
	// as it returns.
	ctx, cancel := context.WithCancel(context.Background())
	s := &relayClientStream{
		ws:           ws,
		pingInterval: pingInterval,
		ctx:          ctx,
		cancel:       cancel,
		notify:       make(chan struct{}, 1),
		readDone:     make(chan struct{}),
		pingDone:     make(chan struct{}),
	}
	go s.readPump()
	go s.pingLoop()
	return s
}

// readPump is the only reader on the socket. It turns every text or binary
// message into stream bytes and ends the stream on any read failure.
func (s *relayClientStream) readPump() {
	defer close(s.readDone)
	for {
		typ, data, err := s.ws.Read(s.ctx)
		if err != nil {
			s.shutdown()
			return
		}
		if typ != websocket.MessageBinary && typ != websocket.MessageText {
			continue
		}
		s.deliver(data)
	}
}

// deliver appends one received message. A stalled consumer is bounded by the
// same buffer the host applies; beyond it the stream closes rather than
// growing without limit.
func (s *relayClientStream) deliver(p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.buf.Len()+len(p) > relayReceiveBuffer {
		s.mu.Unlock()
		s.shutdown()
		return
	}
	_, _ = s.buf.Write(p)
	s.mu.Unlock()
	s.signal()
}

// pingLoop keeps an idle socket alive. A failed ping closes the stream, like
// the host's ping loop.
func (s *relayClientStream) pingLoop() {
	defer close(s.pingDone)
	if s.pingInterval <= 0 {
		return
	}
	ticker := time.NewTicker(s.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(s.ctx, relayClientPingTimeout)
			err := s.ws.Ping(ctx)
			cancel()
			if err != nil {
				s.shutdown()
				return
			}
		}
	}
}

func (s *relayClientStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		s.mu.Lock()
		if s.buf.Len() > 0 {
			n, _ := s.buf.Read(p)
			s.mu.Unlock()
			return n, nil
		}
		if s.closed {
			s.mu.Unlock()
			return 0, io.EOF
		}
		deadline := s.readDeadline
		s.mu.Unlock()

		var timer *time.Timer
		var timeout <-chan time.Time
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timeout = timer.C
		}
		select {
		case <-s.notify:
			if timer != nil {
				timer.Stop()
			}
		case <-timeout:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func (s *relayClientStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	total := 0
	for len(p) > 0 {
		s.mu.Lock()
		closed, deadline := s.closed, s.writeDeadline
		s.mu.Unlock()
		if closed {
			return total, io.ErrClosedPipe
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return total, os.ErrDeadlineExceeded
		}
		n := len(p)
		if n > relayMaxBinaryMessage {
			n = relayMaxBinaryMessage
		}
		if err := s.writeMessage(deadline, p[:n]); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (s *relayClientStream) writeMessage(deadline time.Time, data []byte) error {
	ctx := s.ctx
	if !deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(s.ctx, deadline)
		defer cancel()
	}
	if err := s.ws.Write(ctx, websocket.MessageBinary, data); err != nil {
		// coder/websocket closes the connection on any write error, including
		// a context deadline, so this stream cannot be reused either way.
		s.shutdown()
		if errors.Is(err, context.DeadlineExceeded) {
			return os.ErrDeadlineExceeded
		}
		return err
	}
	return nil
}

func (s *relayClientStream) Close() error {
	s.shutdown()
	<-s.readDone
	<-s.pingDone
	return nil
}

// shutdown tears the socket down, wakes every blocked Read, and stops the
// pumps. It is idempotent and safe from any goroutine.
func (s *relayClientStream) shutdown() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.buf.Reset()
		s.mu.Unlock()
		s.cancel()
		s.signal()
		_ = s.ws.CloseNow()
	})
}

func (s *relayClientStream) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *relayClientStream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.mu.Unlock()
	// A Read already blocked on notify must wake up and re-check the deadline.
	s.signal()
	return nil
}

func (s *relayClientStream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	return nil
}
