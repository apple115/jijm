package remote

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Relay protocol limits (spec §8.3, §8.4, §9.2). A host message is at most
// relayMaxBinaryMessage of payload plus the 4-byte connection id; the send
// side coalesces writes up to that bound or relayCoalesceWindow, whichever
// comes first. A virtual stream buffers at most relayReceiveBuffer of
// device bytes and queues at most relaySendQueueSize writes before it is
// closed, so one stalled phone never starves the others.
const (
	relayMaxBinaryMessage = 64 << 10
	relayReceiveBuffer    = 1 << 20
	relaySendQueueSize    = 256
	// Screen video is real-time: queue only a couple of outgoing fragments so
	// the capture loop absorbs slow links instead of building latency.
	relayScreenCastQueueLimit = 2
	relayCoalesceWindow       = 50 * time.Millisecond
	relayWriteTimeout         = 20 * time.Second
	relayDialTimeout          = 15 * time.Second
	relayPingInterval         = 25 * time.Second
	relayPingTimeout          = 10 * time.Second
	relayReadLimit            = relayMaxBinaryMessage + 4 + 1024
	relayRoomPrefixLen        = 8
)

// errRelayQueueFull closes one virtual stream whose send queue cannot keep
// up. It never takes down the host socket or another device's stream.
var errRelayQueueFull = errors.New("remote: relay stream send queue full")

// RelayConfig names one user-deployed Cloudflare Relay. URL is the worker
// base (https://<name>.workers.dev); Room is the 32-hex room id; HostKey is
// the bearer that proves the host to the Durable Object.
type RelayConfig struct {
	URL     string
	Room    string
	HostKey string
}

// Relay is the host-side WSS client. It dials the worker, keeps the host
// registration alive, and turns DO control frames into virtual streams that
// Server.ServeStream consumes.
type Relay struct {
	cfg  RelayConfig
	logf func(string, ...any)

	mu        sync.Mutex
	serve     func(stream streamConn, remoteAddr string, closeFn func())
	streams   map[uint32]*relayStream
	accepting bool
	ws        *websocket.Conn
	connected bool
	started   bool
	lastErr   string
	ctx       context.Context
	cancel    context.CancelFunc

	done     chan struct{}
	stopped  chan struct{}
	stopOnce sync.Once
	out      chan relayOutgoing
	control  chan []byte
	pumpWG   sync.WaitGroup
}

// relayOutgoing is one binary fragment waiting for the sender goroutine.
type relayOutgoing struct {
	id   uint32
	data []byte
}

// NewRelay builds a relay client. Nothing connects until Start.
func NewRelay(cfg RelayConfig, logf func(string, ...any)) *Relay {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Relay{
		cfg:     cfg,
		logf:    logf,
		streams: map[uint32]*relayStream{},
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
		out:     make(chan relayOutgoing, relaySendQueueSize),
		control: make(chan []byte, relaySendQueueSize),
	}
}

// Start validates the config and launches the reconnect loop. serve receives
// one virtual stream per DO open frame.
func (r *Relay) Start(serve func(stream streamConn, remoteAddr string, closeFn func())) error {
	if r == nil {
		return errors.New("remote: nil relay")
	}
	if serve == nil {
		return errors.New("remote: relay has no serve function")
	}
	if err := validateRelayConfig(r.cfg); err != nil {
		return err
	}
	select {
	case <-r.done:
		return errors.New("remote: relay stopped")
	default:
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		cancel()
		return errors.New("remote: relay already started")
	}
	r.started = true
	r.serve = serve
	r.ctx = ctx
	r.cancel = cancel
	r.mu.Unlock()
	go r.run()
	return nil
}

// Stop ends the connection and every virtual stream. It is idempotent and
// safe on a relay that never started.
func (r *Relay) Stop() {
	if r == nil {
		return
	}
	r.stopOnce.Do(func() {
		close(r.done)
		r.mu.Lock()
		cancel := r.cancel
		ws := r.ws
		started := r.started
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if ws != nil {
			_ = ws.CloseNow()
		}
		if started {
			<-r.stopped
		}
	})
}

// Connected reports whether the host socket is currently registered.
func (r *Relay) Connected() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connected
}

// LastError reports the last connection error, already stripped of secrets.
func (r *Relay) LastError() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastErr
}

func validateRelayConfig(cfg RelayConfig) error {
	if strings.TrimSpace(cfg.URL) == "" {
		return errors.New("remote: relay has no URL")
	}
	if _, err := relayDialURL(cfg); err != nil {
		return err
	}
	if !ValidRelayRoom(cfg.Room) {
		return errors.New("remote: relay room must be 32 lowercase hex characters")
	}
	if strings.TrimSpace(cfg.HostKey) == "" {
		return errors.New("remote: relay has no host key")
	}
	return nil
}

// relayDialURL turns the configured worker base into the host endpoint. An
// https base becomes wss; http (the loopback fixture) becomes ws.
func relayDialURL(cfg RelayConfig) (string, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.URL))
	if err != nil || u.Host == "" {
		return "", errors.New("remote: relay URL is not valid")
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("remote: relay URL scheme %q is not supported", u.Scheme)
	}
	u.Path = "/v1/host"
	u.RawPath = ""
	u.Fragment = ""
	u.User = nil
	q := u.Query()
	q.Set("room", cfg.Room)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// GenerateRelayRoom returns a fresh 16-byte room id as 32 lowercase hex.
func GenerateRelayRoom() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// GenerateRelayHostKey returns a fresh 32-byte host key as raw base64url.
func GenerateRelayHostKey() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}

// roomPrefix is the only part of the room that may reach a log line.
func (r *Relay) roomPrefix() string {
	room := r.cfg.Room
	if len(room) > relayRoomPrefixLen {
		return room[:relayRoomPrefixLen] + "…"
	}
	return room
}

// sanitizeError strips the full room and the host key from an error message
// before it is logged or shown, in case a transport wrapped the URL.
func (r *Relay) sanitizeError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if r.cfg.Room != "" {
		msg = strings.ReplaceAll(msg, r.cfg.Room, r.roomPrefix())
	}
	if r.cfg.HostKey != "" {
		msg = strings.ReplaceAll(msg, r.cfg.HostKey, "[redacted]")
	}
	return msg
}

func (r *Relay) setLastError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.lastErr = ""
		return
	}
	msg := r.sanitizeError(err)
	// A context cancellation is our own Stop, not a fault worth showing.
	if errors.Is(err, context.Canceled) && r.stopping() {
		return
	}
	r.lastErr = msg
}

func (r *Relay) stopping() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// run reconnects with the spec's 0.5 → 30 s ladder plus jitter until Stop.
func (r *Relay) run() {
	defer close(r.stopped)
	steps := [...]time.Duration{
		500 * time.Millisecond,
		time.Second,
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		30 * time.Second,
	}
	attempt := 0
	for {
		if r.stopping() {
			return
		}
		established, err := r.connectOnce()
		if r.stopping() {
			return
		}
		if established {
			attempt = 0
		}
		if err == nil {
			err = errors.New("remote: relay connection ended")
		}
		r.setLastError(err)
		r.logf("relay: disconnected room=%s: %s", r.roomPrefix(), r.sanitizeError(err))

		delay := steps[attempt]
		if attempt < len(steps)-1 {
			attempt++
		}
		jitter := 0.75 + mathrand.Float64()*0.5
		timer := time.NewTimer(time.Duration(float64(delay) * jitter))
		select {
		case <-r.done:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// connectOnce dials the worker and serves one host socket until it fails.
// established reports that the socket came up, which resets the backoff.
func (r *Relay) connectOnce() (established bool, err error) {
	dialCtx, cancelDial := context.WithTimeout(r.ctx, relayDialTimeout)
	ws, resp, err := websocket.Dial(dialCtx, mustRelayDialURL(r.cfg), &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + r.cfg.HostKey},
		},
	})
	cancelDial()
	if err != nil {
		if resp != nil {
			return false, fmt.Errorf("remote: relay dial status %d", resp.StatusCode)
		}
		return false, fmt.Errorf("remote: relay dial: %w", err)
	}
	ws.SetReadLimit(relayReadLimit)

	connCtx, cancelConn := context.WithCancel(r.ctx)
	defer cancelConn()
	defer ws.CloseNow()

	r.mu.Lock()
	r.ws = ws
	r.connected = true
	r.lastErr = ""
	r.streams = map[uint32]*relayStream{}
	r.accepting = true
	r.mu.Unlock()
	r.logf("relay: host connected room=%s", r.roomPrefix())
	defer func() {
		r.mu.Lock()
		if r.ws == ws {
			r.ws = nil
			r.connected = false
		}
		r.mu.Unlock()
	}()

	errs := make(chan error, 2)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		errs <- r.readLoop(connCtx, ws)
	}()
	go func() { errs <- r.sendLoop(connCtx, ws) }()
	go r.pingLoop(connCtx, ws)

	first := <-errs
	cancelConn()
	_ = ws.CloseNow()
	// handleOpen runs on the read loop. Wait for it to return before ending
	// streams so no stream can be registered halfway through the teardown.
	<-readDone
	r.endConnection()
	<-errs
	if first == nil || errors.Is(first, context.Canceled) {
		first = errors.New("remote: relay connection closed")
	}
	return true, first
}

func mustRelayDialURL(cfg RelayConfig) string {
	u, err := relayDialURL(cfg)
	if err != nil {
		// Start validates the same config, so this is unreachable.
		return cfg.URL
	}
	return u
}

// readLoop demultiplexes DO control and binary frames.
func (r *Relay) readLoop(ctx context.Context, ws *websocket.Conn) error {
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		switch typ {
		case websocket.MessageText:
			r.handleControl(data)
		case websocket.MessageBinary:
			if len(data) < 4 {
				r.logf("relay: short binary frame room=%s", r.roomPrefix())
				continue
			}
			id := binary.BigEndian.Uint32(data[:4])
			r.mu.Lock()
			stream := r.streams[id]
			r.mu.Unlock()
			if stream == nil {
				continue
			}
			stream.deliver(data[4:])
		}
	}
}

// relayControl is one DO → host text frame.
type relayControl struct {
	T    string `json:"t"`
	ID   uint32 `json:"id"`
	IP   string `json:"ip"`
	Code int    `json:"code"`
}

func (r *Relay) handleControl(raw []byte) {
	var ctl relayControl
	if err := json.Unmarshal(raw, &ctl); err != nil {
		r.logf("relay: malformed control room=%s", r.roomPrefix())
		return
	}
	switch ctl.T {
	case "open":
		r.handleOpen(ctl.ID, ctl.IP)
	case "close":
		r.mu.Lock()
		stream := r.streams[ctl.ID]
		r.mu.Unlock()
		if stream != nil {
			stream.closeLocal(false)
		}
	}
}

func (r *Relay) handleOpen(id uint32, ip string) {
	r.mu.Lock()
	if !r.accepting {
		r.mu.Unlock()
		return
	}
	old := r.streams[id]
	serve := r.serve
	var stream *relayStream
	if serve != nil {
		delete(r.streams, id)
		// Registering the pump under the same lock that endConnection uses
		// to stop accepting is what keeps pumpWG.Add from racing Wait.
		stream = newRelayStream(r, id)
		r.streams[id] = stream
	}
	r.mu.Unlock()
	if old != nil {
		old.closeLocal(false)
	}
	if stream == nil {
		return
	}
	addr := strings.TrimSpace(ip)
	if addr == "" {
		// The DO did not pass CF-Connecting-IP; the conn id is the rate
		// bucket key the spec names for that case.
		addr = fmt.Sprintf("relay-%d", id)
	}
	go serve(stream, addr, func() { _ = stream.Close() })
}

// endConnection stops accepting virtual streams, closes the ones this host
// connection carried, and waits for their pumps. Stream registration and this
// teardown share r.mu, so every pumpWG.Add is ordered before the Wait.
func (r *Relay) endConnection() {
	r.mu.Lock()
	r.accepting = false
	streams := r.streams
	r.streams = map[uint32]*relayStream{}
	r.mu.Unlock()
	for _, stream := range streams {
		stream.closeLocal(false)
	}
	r.pumpWG.Wait()
	r.drainQueues()
}

// drainQueues drops fragments left from the previous connection so they are
// never written with stale conn ids on the next one.
func (r *Relay) drainQueues() {
	for {
		select {
		case <-r.out:
		case <-r.control:
		default:
			return
		}
	}
}

func (r *Relay) removeStream(id uint32, stream *relayStream) {
	r.mu.Lock()
	if r.streams[id] == stream {
		delete(r.streams, id)
	}
	r.mu.Unlock()
}

// sendControl queues one text frame. Control frames never block a connection
// teardown: when the queue is full the socket is about to be torn down too.
func (r *Relay) sendControl(msg []byte) {
	select {
	case <-r.done:
		return
	default:
	}
	select {
	case r.control <- msg:
	default:
		r.logf("relay: control queue full room=%s", r.roomPrefix())
	}
}

func relayCloseControl(id uint32) []byte {
	raw, err := json.Marshal(struct {
		T  string `json:"t"`
		ID uint32 `json:"id"`
	}{T: "close", ID: id})
	if err != nil {
		return nil
	}
	return raw
}

// sendLoop is the only writer on the host socket. It gives control frames
// priority, then coalesces consecutive fragments of one stream into messages
// of at most relayMaxBinaryMessage within relayCoalesceWindow.
func (r *Relay) sendLoop(ctx context.Context, ws *websocket.Conn) error {
	var pending *relayOutgoing
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg := <-r.control:
			if err := writeRelayFrame(ctx, ws, websocket.MessageText, msg); err != nil {
				return err
			}
			continue
		default:
		}

		var frag relayOutgoing
		if pending != nil {
			frag = *pending
			pending = nil
		} else {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case msg := <-r.control:
				if err := writeRelayFrame(ctx, ws, websocket.MessageText, msg); err != nil {
					return err
				}
				continue
			case frag = <-r.out:
			}
		}

		buf := frag.data
		timer := time.NewTimer(relayCoalesceWindow)
	drain:
		for len(buf) < relayMaxBinaryMessage {
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case next := <-r.out:
				if next.id != frag.id {
					pending = &next
					break drain
				}
				room := relayMaxBinaryMessage - len(buf)
				if len(next.data) > room {
					buf = append(buf, next.data[:room]...)
					pending = &relayOutgoing{id: next.id, data: next.data[room:]}
					break drain
				}
				buf = append(buf, next.data...)
			case <-timer.C:
				break drain
			}
		}
		timer.Stop()

		msg := make([]byte, 4+len(buf))
		binary.BigEndian.PutUint32(msg[:4], frag.id)
		copy(msg[4:], buf)
		if err := writeRelayFrame(ctx, ws, websocket.MessageBinary, msg); err != nil {
			return err
		}
	}
}

func writeRelayFrame(ctx context.Context, ws *websocket.Conn, typ websocket.MessageType, data []byte) error {
	writeCtx, cancel := context.WithTimeout(ctx, relayWriteTimeout)
	defer cancel()
	return ws.Write(writeCtx, typ, data)
}

// pingLoop notices a silently dead socket; the read loop cannot. Two
// consecutive failures are required so a single transient blip does not drop
// the host socket and kick every device out of the relay room.
func (r *Relay) pingLoop(ctx context.Context, ws *websocket.Conn) {
	ticker := time.NewTicker(relayPingInterval)
	defer ticker.Stop()
	consecutiveFailures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, relayPingTimeout)
			err := ws.Ping(pingCtx)
			cancel()
			if err == nil {
				consecutiveFailures = 0
				continue
			}
			consecutiveFailures++
			if consecutiveFailures >= 2 {
				_ = ws.CloseNow()
				return
			}
		}
	}
}

// relayStream is one device connection multiplexed over the host socket. It
// is a streamConn: the server's handshake and frame loop use it unchanged.
type relayStream struct {
	r  *Relay
	id uint32

	streamBuffer
	writeDeadline time.Time

	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func newRelayStream(r *Relay, id uint32) *relayStream {
	s := &relayStream{
		r:  r,
		id: id,

		send: make(chan []byte, relaySendQueueSize),
		done: make(chan struct{}),
	}
	r.pumpWG.Add(1)
	go func() {
		defer r.pumpWG.Done()
		s.pump()
	}()
	return s
}

// pump forwards this stream's queued writes to the shared sender. The queue
// is per stream, so a blocked socket only fills the stream that caused it.
func (s *relayStream) pump() {
	for {
		select {
		case <-s.done:
			return
		case chunk := <-s.send:
			select {
			case <-s.done:
				return
			case s.r.out <- relayOutgoing{id: s.id, data: chunk}:
			}
		}
	}
}

// WriteScreenCastFrame delivers one video frame with backpressure instead of
// closing the stream when the socket cannot keep up. The shared outbound
// queue is kept nearly empty for video, so a slow link blocks the capture loop
// (which drops raw frames before encoding) rather than accumulating stale
// frames until the per-stream queue overflows.
func (s *relayStream) WriteScreenCastFrame(ctx context.Context, p []byte) error {
	if len(p) == 0 {
		return nil
	}
	chunks := (len(p) + relayMaxBinaryMessage - 1) / relayMaxBinaryMessage
	deadline := time.NewTimer(screenCastWriteTimeout)
	defer deadline.Stop()
	for len(s.send) > 0 || len(s.r.out) > relayScreenCastQueueLimit ||
		cap(s.send)-len(s.send) < chunks {
		select {
		case <-s.done:
			return io.ErrClosedPipe
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return os.ErrDeadlineExceeded
		case <-time.After(5 * time.Millisecond):
		}
	}
	for len(p) > 0 {
		n := min(len(p), relayMaxBinaryMessage)
		chunk := append([]byte(nil), p[:n]...)
		select {
		case s.send <- chunk:
			p = p[n:]
		case <-s.done:
			return io.ErrClosedPipe
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *relayStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	select {
	case <-s.done:
		return 0, io.ErrClosedPipe
	default:
	}
	if deadline := s.writeDeadlineValue(); !deadline.IsZero() && !time.Now().Before(deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > relayMaxBinaryMessage {
			n = relayMaxBinaryMessage
		}
		chunk := append([]byte(nil), p[:n]...)
		select {
		case s.send <- chunk:
			total += n
			p = p[n:]
		case <-s.done:
			return total, io.ErrClosedPipe
		default:
			s.r.logf("relay: stream queue full room=%s id=%d", s.r.roomPrefix(), s.id)
			s.closeLocal(true)
			return total, errRelayQueueFull
		}
	}
	return total, nil
}

func (s *relayStream) writeDeadlineValue() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeDeadline
}

func (s *relayStream) Close() error {
	s.closeLocal(true)
	return nil
}

// closeLocal ends the stream and wakes its readers. A host-initiated close
// echoes a close control to the DO; a DO-initiated one does not.
func (s *relayStream) closeLocal(sendControl bool) {
	s.closeOnce.Do(func() {
		if sendControl {
			s.r.sendControl(relayCloseControl(s.id))
		}
		s.closeRead()
		close(s.done)
		s.r.removeStream(s.id, s)
	})
}

// deliver appends device bytes to the receive buffer, closing the stream if
// the bounded buffer would overflow.
func (s *relayStream) deliver(payload []byte) {
	if !s.bufferIncoming(payload) {
		s.r.logf("relay: stream receive buffer full room=%s id=%d", s.r.roomPrefix(), s.id)
		s.closeLocal(true)
	}
}

func (s *relayStream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	return nil
}
