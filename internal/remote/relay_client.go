package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"jijm/internal/model"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type RelayClientConfig struct {
	URL            string
	Room           string
	PingInterval   time.Duration
	ConnectTimeout time.Duration

	Link string
}

const RelayCandidateAddr = model.RelayCandidateAddr

var relayClientPingTimeout = relayWriteTimeout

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

func ClientConfigWithRelay(cfg ClientConfig, relay RelayClientConfig) ClientConfig {
	addrs := make([]string, 0, len(cfg.Addrs)+1)
	addrs = append(addrs, cfg.Addrs...)
	addrs = append(addrs, RelayCandidateAddr)
	cfg.Addrs = addrs
	cfg.Dialer = RelayFallbackDialer(cfg.Dialer, relay)
	return cfg
}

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

type relayClientStream struct {
	ws           *websocket.Conn
	pingInterval time.Duration

	ctx    context.Context
	cancel context.CancelFunc

	writeMu sync.Mutex

	streamBuffer
	writeDeadline time.Time

	closeOnce sync.Once
	readDone  chan struct{}
	pingDone  chan struct{}
}

func newRelayClientStream(ws *websocket.Conn, pingInterval time.Duration) *relayClientStream {

	ctx, cancel := context.WithCancel(context.Background())
	s := &relayClientStream{
		ws:           ws,
		pingInterval: pingInterval,
		ctx:          ctx,
		cancel:       cancel,

		readDone: make(chan struct{}),
		pingDone: make(chan struct{}),
	}
	go s.readPump()
	go s.pingLoop()
	return s
}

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

func (s *relayClientStream) deliver(p []byte) {
	if !s.bufferIncoming(p) {
		s.shutdown()
	}
}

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

func (s *relayClientStream) shutdown() {
	s.closeOnce.Do(func() {
		s.closeRead()
		s.cancel()
		_ = s.ws.CloseNow()
	})
}

func (s *relayClientStream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	return nil
}

func (c RelayClientConfig) StreamDialer() Dialer {
	return func(ctx context.Context, _, _ string) (StreamConn, error) {
		return dialRelayClientStream(ctx, c)
	}
}
