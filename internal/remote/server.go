package remote

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

const (
	maxHandshakeLine     = 4 << 10
	handshakeTimeout     = 5 * time.Second
	uiCallTimeout        = 10 * time.Second
	maxConnections       = 8
	sendQueueSize        = 256
	maxHandshakeAttempts = 10
	handshakeWindow      = time.Minute
)

// terminalPushInterval is how often a subscribed run's cached terminal text
// is compared and pushed. It is a variable so tests can shorten it.
var terminalPushInterval = time.Second

// Config configures the mobile listener.
type Config struct {
	// Addr overrides the listen address (host:port). When empty the server
	// listens on all interfaces at Port.
	Addr    string
	Port    int
	ALPN    string
	CertPEM []byte
	KeyPEM  []byte
	Devices []Device
}

// Backend is implemented by the desktop App. Its methods run on the UI thread
// and must only read in-memory state or start asynchronous work.
type Backend interface {
	Snapshot() Snapshot
	Chat(chatID string) (ChatSnapshot, error)
	SubscribeChat(chatID string) error
	Send(chatID, text string) error
	NewChat(projectID string) (string, error)
	ResolveApproval(chatID string, permissionID int, allow bool) error
	Interrupt(runID string) error
	Terminal(runID string) (TerminalText, bool)
	RequestTerminal(runID string)
}

// Server is the QUIC listener embedded in the desktop app.
type Server struct {
	cfg     Config
	backend Backend
	post    func(func())

	mu             sync.Mutex
	ln             *quic.Listener
	addr           net.Addr
	conns          map[*conn]struct{}
	devices        []Device
	handshakeTimes map[string][]time.Time
	closed         bool

	publishMu    sync.Mutex
	lastChats    listCache
	lastRuns     listCache
	lastProjects listCache
}

type listCache struct {
	body  []byte
	frame []byte
}

// New creates a server. Nothing is bound until Start.
func New(cfg Config, backend Backend, post func(func())) *Server {
	if cfg.ALPN == "" {
		cfg.ALPN = ALPN
	}
	if post == nil {
		post = func(fn func()) { fn() }
	}
	return &Server{
		cfg:            cfg,
		backend:        backend,
		post:           post,
		conns:          map[*conn]struct{}{},
		devices:        append([]Device(nil), cfg.Devices...),
		handshakeTimes: map[string][]time.Time{},
	}
}

// Start binds the QUIC listener and begins accepting connections.
func (s *Server) Start() error {
	if s == nil {
		return errors.New("remote: nil server")
	}
	s.mu.Lock()
	if s.ln != nil {
		s.mu.Unlock()
		return errors.New("remote: server already started")
	}
	port := s.cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	if port < MinPort || port > MaxPort {
		s.mu.Unlock()
		return fmt.Errorf("remote: port %d out of range", port)
	}
	if len(s.cfg.CertPEM) == 0 || len(s.cfg.KeyPEM) == 0 {
		s.mu.Unlock()
		return errors.New("remote: server has no certificate")
	}
	tlsConfig, err := NewTLSConfig(s.cfg.CertPEM, s.cfg.KeyPEM)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	tlsConfig.NextProtos = []string{s.cfg.ALPN}
	addr := s.cfg.Addr
	if addr == "" {
		addr = fmt.Sprintf(":%d", port)
	}
	ln, err := quic.ListenAddr(addr, tlsConfig, &quic.Config{
		HandshakeIdleTimeout: handshakeTimeout,
		MaxIdleTimeout:       30 * time.Second,
		KeepAlivePeriod:      10 * time.Second,
		MaxIncomingStreams:   1,
	})
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.ln = ln
	s.addr = ln.Addr()
	s.closed = false
	s.mu.Unlock()
	go s.acceptLoop(ln)
	return nil
}

// Stop closes the listener and every active connection. It is idempotent.
func (s *Server) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	ln := s.ln
	s.ln = nil
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	for _, c := range conns {
		c.close()
	}
}

// Addr reports the bound address, or nil before Start.
func (s *Server) Addr() net.Addr {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Connected reports how many authenticated-or-handshaking connections are open.
func (s *Server) Connected() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// SetDevices replaces the paired device list and closes the connections of
// devices that are no longer paired. A removed phone must lose access at
// once, not at its next handshake.
func (s *Server) SetDevices(devices []Device) {
	if s == nil {
		return
	}
	next := append([]Device(nil), devices...)
	keep := make(map[string]bool, len(next))
	for _, d := range next {
		keep[d.ID] = true
	}
	s.mu.Lock()
	s.devices = next
	var dropped []*conn
	for c := range s.conns {
		if c.deviceID != "" && !keep[c.deviceID] {
			dropped = append(dropped, c)
		}
	}
	s.mu.Unlock()
	for _, c := range dropped {
		c.close()
	}
}

// Devices returns a copy of the paired device list.
func (s *Server) Devices() []Device {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Device, len(s.devices))
	for i, d := range s.devices {
		d.PSK = append([]byte(nil), d.PSK...)
		out[i] = d
	}
	return out
}

// PairingURI builds the jijm://pair URI for a known device.
func (s *Server) PairingURI(deviceID, deviceName string, hosts []string) (string, error) {
	if s == nil {
		return "", errors.New("remote: nil server")
	}
	s.mu.Lock()
	var device Device
	found := false
	for _, d := range s.devices {
		if d.ID == deviceID {
			device = d
			found = true
			break
		}
	}
	port := s.cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	certPEM := s.cfg.CertPEM
	s.mu.Unlock()
	if !found {
		return "", fmt.Errorf("remote: unknown device %q", deviceID)
	}
	fingerprint, err := CertificateFingerprint(certPEM)
	if err != nil {
		return "", err
	}
	return PairingURI(Pairing{
		Version:         ProtocolVersion,
		DeviceID:        deviceID,
		DeviceName:      deviceName,
		CertFingerprint: fingerprint,
		PSK:             device.PSK,
		Port:            port,
		Hosts:           hosts,
	})
}

// Publish pushes changed state to every connection. Call it on the UI thread
// at most 10 times per second.
func (s *Server) Publish() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed || s.backend == nil || len(s.conns) == 0 {
		s.mu.Unlock()
		return
	}
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	snapshot := s.backend.Snapshot()
	chatsFrame, chatsChanged := s.listFrame(&s.lastChats, "chats", chatsEvent{
		Version: snapshot.Version, Chats: nonNilChats(snapshot.Chats),
	})
	runsFrame, runsChanged := s.listFrame(&s.lastRuns, "runs", runsEvent{
		Version: snapshot.Version, Runs: nonNilRuns(snapshot.Runs),
	})
	projectsFrame, projectsChanged := s.listFrame(&s.lastProjects, "projects", projectsEvent{
		Version: snapshot.Version, Projects: nonNilProjects(snapshot.Projects),
	})
	now := time.Now()
	for _, c := range conns {
		resync := c.takeResync()
		if resync || chatsChanged {
			c.pushRaw(chatsFrame)
		}
		if resync || runsChanged {
			c.pushRaw(runsFrame)
		}
		if resync || projectsChanged {
			c.pushRaw(projectsFrame)
		}
		if chatID, version := c.chatState(); chatID != "" {
			if chat, err := s.backend.Chat(chatID); err == nil && (resync || chat.Version != version) {
				c.setChat(chatID, chat.Version)
				c.pushEvent("chat", chatEvent{
					ChatID: chatID, Version: chat.Version,
					Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
				})
			}
		}
		c.publishTerminal(s.backend, now, resync)
	}
}

// Notice broadcasts a one-line notice to connected clients.
func (s *Server) Notice(text string, isError bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		c.pushEvent("notice", noticeEvent{Text: text, IsError: isError})
	}
}

func (s *Server) listFrame(cache *listCache, name string, data any) ([]byte, bool) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	if cache.frame != nil && bytes.Equal(raw, cache.body) {
		return cache.frame, false
	}
	frame, err := json.Marshal(event{Event: name, Data: json.RawMessage(raw)})
	if err != nil {
		return nil, false
	}
	cache.body = raw
	cache.frame = frame
	return frame, true
}

func (s *Server) acceptLoop(ln *quic.Listener) {
	for {
		qconn, err := ln.Accept(context.Background())
		if err != nil {
			return
		}
		if !s.admit(qconn) {
			_ = qconn.CloseWithError(0, "rejected")
			continue
		}
		go s.serveConn(qconn)
	}
}

func (s *Server) admit(qconn *quic.Conn) bool {
	ip := connIPPString(qconn)
	s.mu.Lock()
	if s.closed || len(s.conns) >= maxConnections {
		s.mu.Unlock()
		return false
	}
	s.mu.Unlock()
	return s.allowHandshake(ip, time.Now())
}

func connIPPString(qconn *quic.Conn) string {
	addr := qconn.RemoteAddr()
	if udp, ok := addr.(*net.UDPAddr); ok {
		return udp.IP.String()
	}
	return addr.String()
}

func (s *Server) allowHandshake(ip string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.Add(-handshakeWindow)
	times := s.handshakeTimes[ip]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= maxHandshakeAttempts {
		s.handshakeTimes[ip] = kept
		return false
	}
	s.handshakeTimes[ip] = append(kept, now)
	return true
}

func (s *Server) device(id string) (Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.ID == id {
			return d, true
		}
	}
	return Device{}, false
}

func (s *Server) touchDevice(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.devices {
		if s.devices[i].ID == id {
			s.devices[i].LastSeen = time.Now().UnixMilli()
			return
		}
	}
}

func (s *Server) removeConn(c *conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

// conn is one authenticated QUIC connection.
type conn struct {
	srv    *Server
	qconn  *quic.Conn
	stream *quic.Stream
	codec  *FrameCodec

	deviceID   string
	deviceName string

	queue     chan []byte
	done      chan struct{}
	closeOnce sync.Once

	mu               sync.Mutex
	chatID           string
	chatVersion      uint64
	runID            string
	resync           bool
	lastTerminalAt   time.Time
	lastTerminalText string
}

func (s *Server) serveConn(qconn *quic.Conn) {
	c := &conn{
		srv:    s,
		qconn:  qconn,
		queue:  make(chan []byte, sendQueueSize),
		done:   make(chan struct{}),
		resync: true,
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = qconn.CloseWithError(0, "")
		return
	}
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.removeConn(c)
		c.close()
	}()

	stream, err := qconn.AcceptStream(qconn.Context())
	if err != nil {
		return
	}
	c.stream = stream

	_ = stream.SetReadDeadline(time.Now().Add(handshakeTimeout))
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		return
	}
	var hello helloMessage
	if err := json.Unmarshal(line, &hello); err != nil {
		return
	}
	if hello.T != "hello" || hello.V != ProtocolVersion {
		return
	}
	device, ok := s.device(hello.DeviceID)
	if !ok {
		return
	}
	nonce, err := base64.RawURLEncoding.DecodeString(hello.CNonce)
	if err != nil || len(nonce) != 32 {
		return
	}
	proof, err := base64.RawURLEncoding.DecodeString(hello.Proof)
	if err != nil || len(proof) != 32 {
		return
	}
	if !hmac.Equal(proof, HelloProof(device.PSK, hello.V, hello.DeviceID, hello.CNonce)) {
		return
	}

	sNonce, err := randomToken(32)
	if err != nil {
		return
	}
	welcome, err := json.Marshal(welcomeMessage{
		T:      "welcome",
		V:      ProtocolVersion,
		SNonce: sNonce,
		Proof:  base64.RawURLEncoding.EncodeToString(WelcomeProof(device.PSK, ProtocolVersion, hello.DeviceID, hello.CNonce, sNonce)),
	})
	if err != nil {
		return
	}
	_ = stream.SetWriteDeadline(time.Now().Add(handshakeTimeout))
	_, err = stream.Write(append(welcome, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		return
	}

	c2s, s2c := SessionKeys(device.PSK, ProtocolVersion, hello.DeviceID, hello.CNonce, sNonce)
	c.codec = NewFrameCodec(c2s, s2c)
	c.deviceID = device.ID
	c.deviceName = device.Name
	if hello.DeviceName != "" {
		c.deviceName = hello.DeviceName
	}
	s.touchDevice(device.ID)

	go c.writeLoop()
	c.pushEvent("hello", helloEvent{ServerVersion: ServerVersion, DeviceName: c.deviceName})

	for {
		frame, err := readWireFrame(stream)
		if err != nil {
			return
		}
		plaintext, err := c.codec.Open(DirectionC2S, frame)
		if err != nil {
			return
		}
		var req request
		if err := json.Unmarshal(plaintext, &req); err != nil {
			c.respondError(0, "bad_request", "malformed request")
			continue
		}
		c.handleRequest(req)
	}
}

func (c *conn) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case frame := <-c.queue:
			_ = c.stream.SetWriteDeadline(time.Now().Add(2 * uiCallTimeout))
			if _, err := c.stream.Write(frame); err != nil {
				c.close()
				return
			}
		}
	}
}

func (c *conn) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.qconn.CloseWithError(0, "")
	})
}

func (c *conn) enqueue(frame []byte) {
	if frame == nil {
		return
	}
	select {
	case <-c.done:
		return
	case c.queue <- frame:
		return
	default:
	}
	// Bounded queue overflow: drop the oldest frame and ask the next Publish
	// for a full resend.
	select {
	case <-c.queue:
	default:
	}
	select {
	case c.queue <- frame:
	default:
	}
	c.mu.Lock()
	c.resync = true
	c.mu.Unlock()
}

func (c *conn) pushEvent(name string, data any) {
	raw, err := json.Marshal(event{Event: name, Data: data})
	if err != nil {
		return
	}
	c.pushRaw(raw)
}

// pushRaw seals one plaintext JSON message and queues it for the writer.
func (c *conn) pushRaw(raw []byte) {
	c.enqueue(c.codec.Seal(DirectionS2C, raw))
}

func (c *conn) respond(id int64, result any) {
	raw, err := json.Marshal(response{ID: id, OK: true, Result: result})
	if err != nil {
		return
	}
	c.enqueue(c.codec.Seal(DirectionS2C, raw))
}

func (c *conn) respondError(id int64, code, message string) {
	raw, err := json.Marshal(response{ID: id, OK: false, Error: &protocolError{Code: code, Message: message}})
	if err != nil {
		return
	}
	c.enqueue(c.codec.Seal(DirectionS2C, raw))
}

func (c *conn) takeResync() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	resync := c.resync
	c.resync = false
	return resync
}

func (c *conn) setChat(chatID string, version uint64) {
	c.mu.Lock()
	c.chatID = chatID
	c.chatVersion = version
	c.mu.Unlock()
}

func (c *conn) chatState() (string, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chatID, c.chatVersion
}

func (c *conn) setRun(runID string, now time.Time) {
	c.mu.Lock()
	c.runID = runID
	c.lastTerminalAt = now.Add(-terminalPushInterval)
	c.lastTerminalText = ""
	c.mu.Unlock()
}

func (c *conn) clearRun() {
	c.mu.Lock()
	c.runID = ""
	c.mu.Unlock()
}

func (c *conn) publishTerminal(backend Backend, now time.Time, resync bool) {
	c.mu.Lock()
	runID := c.runID
	due := resync || now.Sub(c.lastTerminalAt) >= terminalPushInterval
	c.mu.Unlock()
	if runID == "" || !due {
		return
	}
	backend.RequestTerminal(runID)
	text, _ := backend.Terminal(runID)
	c.mu.Lock()
	c.lastTerminalAt = now
	changed := text.Text != c.lastTerminalText
	if changed {
		c.lastTerminalText = text.Text
	}
	c.mu.Unlock()
	if changed || resync {
		c.pushEvent("terminal", terminalEvent{RunID: runID, TerminalText: text})
	}
}

// callUI posts fn to the UI thread and waits for it. It reports false on
// timeout; callers must not read captured results after a false return.
func (s *Server) callUI(fn func()) bool {
	done := make(chan struct{})
	s.post(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
		return true
	case <-time.After(uiCallTimeout):
		return false
	}
}

func (c *conn) handleRequest(req request) {
	s := c.srv
	if s.backend == nil {
		c.respondError(req.ID, "not_ready", "desktop is not ready")
		return
	}
	switch req.Method {
	case "chat.open":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var snapshot ChatSnapshot
		var callErr error
		if !s.callUI(func() {
			if err := s.backend.SubscribeChat(params.ChatID); err != nil {
				callErr = err
				return
			}
			snapshot, callErr = s.backend.Chat(params.ChatID)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.setChat(params.ChatID, snapshot.Version)
		c.respond(req.ID, map[string]any{})
		c.pushEvent("chat", chatEvent{
			ChatID: params.ChatID, Version: snapshot.Version,
			Items: nonNilItems(snapshot.Items), Truncated: snapshot.Truncated,
		})

	case "chat.close":
		c.setChat("", 0)
		c.respond(req.ID, map[string]any{})

	case "chat.send":
		var params struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.Send(params.ChatID, params.Text) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.new":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		var chatID string
		var callErr error
		if !s.callUI(func() { chatID, callErr = s.backend.NewChat(params.ProjectID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{"chat_id": chatID})

	case "approval.resolve":
		var params struct {
			ChatID       string `json:"chat_id"`
			PermissionID int    `json:"permission_id"`
			Allow        bool   `json:"allow"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var callErr error
		if !s.callUI(func() {
			callErr = s.backend.ResolveApproval(params.ChatID, params.PermissionID, params.Allow)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "run.interrupt":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.Interrupt(params.RunID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.watch":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return
		}
		var text TerminalText
		var callErr error
		if !s.callUI(func() {
			found := false
			for _, run := range s.backend.Snapshot().Runs {
				if run.ID == params.RunID {
					found = true
					break
				}
			}
			if !found {
				callErr = ErrUnknownRun
				return
			}
			s.backend.RequestTerminal(params.RunID)
			text, _ = s.backend.Terminal(params.RunID)
			if text.Address == "" {
				callErr = ErrNotReady
			}
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.setRun(params.RunID, time.Now())
		c.respond(req.ID, map[string]any{"address": text.Address})

	case "terminal.unwatch":
		c.clearRun()
		c.respond(req.ID, map[string]any{})

	case "ping":
		c.respond(req.ID, map[string]any{"server_ms": time.Now().UnixMilli()})

	default:
		c.respondError(req.ID, "bad_request", "unknown method")
	}
}

func decodeParams(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// readHandshakeLine reads a newline-terminated line without reading past it,
// so the same stream can then carry binary frames.
func readHandshakeLine(r io.Reader, max int) ([]byte, error) {
	line := make([]byte, 0, 256)
	var b [1]byte
	for {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, err
		}
		if b[0] == '\n' {
			if len(line) == 0 {
				return nil, errors.New("remote: empty handshake line")
			}
			return line, nil
		}
		line = append(line, b[0])
		if len(line) > max {
			return nil, errors.New("remote: handshake line too long")
		}
	}
}

// readWireFrame reads one length-prefixed frame, enforcing the 1 MiB limit
// before allocating the body.
func readWireFrame(r io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(header[:])
	if size > MaxFrameSize {
		return nil, ErrFrameTooLarge
	}
	frame := make([]byte, frameHeaderSize+int(size))
	copy(frame, header[:])
	if _, err := io.ReadFull(r, frame[frameHeaderSize:]); err != nil {
		return nil, err
	}
	return frame, nil
}
