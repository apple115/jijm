package remote

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/quic-go/quic-go"
)

const (
	maxHandshakeLine = 4 << 10
	uiCallTimeout    = 10 * time.Second
	// maxConnections leaves room for stale authenticated connections: after an
	// app switch or kill the old connection lingers for the full idle window
	// (up to two minutes), and the connect race opens one connection per
	// candidate host, so 8 slots can fill up during rapid relaunches.
	maxConnections       = 16
	sendQueueSize        = 256
	maxHandshakeAttempts = 10
	handshakeWindow      = time.Minute
)

var (
	// handshakeTimeout bounds the whole pre-auth phase: accepting the
	// protocol stream, reading hello and writing welcome.
	handshakeTimeout = 5 * time.Second
	// terminalPushInterval is how often a subscribed run's cached terminal
	// text is compared and pushed. It is a variable so tests can shorten it.
	terminalPushInterval = time.Second

	// shellPushInterval bounds how often a watched personal shell is pushed.
	// The screen changes at typing speed, so a few Hz is plenty and keeps a
	// large scrollback from flooding the wire.
	shellPushInterval = 500 * time.Millisecond
)

// maxRunKeys bounds one terminal.keys request. The phone's shortcut bar
// sends one key per tap, so a small cap keeps a malformed or hostile client
// from flooding a worker's terminal through one request.
const maxRunKeys = 8

// runKeyAllowlist is the fixed set of named keys a phone may send. Names are
// protocol tokens, never raw escape bytes, so the desktop alone decides what
// each one types.
var runKeyAllowlist = map[string]bool{
	"enter":  true,
	"esc":    true,
	"tab":    true,
	"up":     true,
	"down":   true,
	"left":   true,
	"right":  true,
	"ctrl+a": true,
	"ctrl+c": true,
	"ctrl+d": true,
	"ctrl+e": true,
	"ctrl+k": true,
	"ctrl+l": true,
	"ctrl+r": true,
	"ctrl+u": true,
	"ctrl+w": true,
	"ctrl+z": true,
}

// validRunKeys reports whether keys is a non-empty, bounded list of names
// the allowlist knows.
func validRunKeys(keys []string) bool {
	if len(keys) < 1 || len(keys) > maxRunKeys {
		return false
	}
	for _, key := range keys {
		if !runKeyAllowlist[key] {
			return false
		}
	}
	return true
}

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
	// Hosts reports the addresses the phone should try on its next
	// reconnect. It is called for each post-auth hello; nil omits the list.
	Hosts func() []string
	// SyncEpoch overrides the random per-process epoch reported in hello.
	// Tests use it to compare epochs deterministically.
	SyncEpoch string
	// Logf receives connection diagnostics. It is optional; nil discards them.
	// Callers must never pass PSK or certificate material.
	Logf func(format string, args ...any)
}

// Backend is implemented by the desktop App. Except for the Git reads and
// ChatImage, its methods run on the UI thread and must only read in-memory
// state or start asynchronous work. GitStatus and GitDiff block for up to
// ~45s; ChatImage reads a file and may re-encode it. All three must be called
// from a background goroutine; their implementations post the chat or project
// lookup to the UI thread themselves.
type Backend interface {
	Snapshot() Snapshot
	Chat(chatID string) (ChatSnapshot, error)
	ChatSettings(chatID string) (ChatSettings, error)
	SetChatModel(chatID, value string) error
	SetChatEffort(chatID, value string) error
	SetChatPermission(chatID, value string) error
	SubscribeChat(chatID string) error
	Send(chatID, text string, images []ChatImageUpload) error
	NewChat(projectID string) (string, error)
	ResolveApproval(chatID string, permissionID int, allow bool) error
	Interrupt(runID string) error
	SendRunKeys(runID string, keys []string) error
	Terminal(runID string) (TerminalText, bool)
	RequestTerminal(runID string)
	GitStatus(projectID string) (GitStatusResult, error)
	GitDiff(projectID string, entry GitEntry) (GitFileDiffResult, error)
	ChatImage(chatID, itemID string, index int) (ChatImageResult, error)
	// The personal shell methods project the "open shell" drawer: its state,
	// its plain-text screen, and writes to the same pty a desktop keystroke
	// reaches. They are not an ANSI/attach terminal.
	ShellState() ShellStatusResult
	ShellStart() error
	ShellRestart() error
	ShellText() ShellTextResult
	ShellInput(text string, enter bool) error
	ShellKeys(keys []string) error
}

// The fixed vocabularies the setters accept. They mirror the desktop app's
// effortChoices and permissionModeChoices; the wire rejects anything else.
var (
	effortValues         = []string{"", "low", "medium", "high", "xhigh", "max"}
	permissionModeValues = []string{"dontAsk", "default", "acceptEdits", "plan", "auto"}
)

func validEffortValue(value string) bool {
	for _, choice := range effortValues {
		if value == choice {
			return true
		}
	}
	return false
}

func validPermissionModeValue(value string) bool {
	for _, choice := range permissionModeValues {
		if value == choice {
			return true
		}
	}
	return false
}

// chatSendError returns the bad_request message for a chat.send that the
// desktop cannot accept, or "" when the turn is valid. The byte budget is
// checked on decoded bytes so the base64 body still fits one encrypted frame.
func chatSendError(text string, images []ChatImageUpload) string {
	if len(images) > MaxChatImages {
		return fmt.Sprintf("at most %d images per message", MaxChatImages)
	}
	if strings.TrimSpace(text) == "" && len(images) == 0 {
		return "text or images required"
	}
	total := 0
	for i, img := range images {
		switch img.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return fmt.Sprintf("image %d has unsupported media type", i+1)
		}
		if len(img.Data) == 0 {
			return fmt.Sprintf("image %d has no data", i+1)
		}
		total += len(img.Data)
	}
	if total > MaxChatUploadBytes {
		return fmt.Sprintf("images exceed %d KiB", MaxChatUploadBytes>>10)
	}
	return ""
}

// maxGitTextBytes caps one GitText so a status or diff response always fits
// one encrypted frame. A diff result carries two sections, so even both at
// the cap stay well under MaxFrameSize.
const maxGitTextBytes = 300 << 10

// clampGitText cuts text over the cap at a UTF-8 boundary and marks it.
func clampGitText(t GitText) GitText {
	if len(t.Text) <= maxGitTextBytes {
		return t
	}
	cut := maxGitTextBytes
	for cut > 0 && !utf8.RuneStart(t.Text[cut]) {
		cut--
	}
	t.Text = t.Text[:cut]
	t.Truncated = true
	return t
}

// nonNilGitStatus makes the list fields arrays even for a backend that left
// them nil, so the client never decodes null into a non-optional list.
func nonNilGitStatus(result GitStatusResult) GitStatusResult {
	if result.Entries == nil {
		result.Entries = []GitEntry{}
	}
	if result.Log == nil {
		result.Log = []GitCommitSummary{}
	}
	result.Stat = clampGitText(result.Stat)
	return result
}

// clampGitDiffResult applies the per-section text cap to one file diff.
func clampGitDiffResult(result GitFileDiffResult) GitFileDiffResult {
	result.Staged = clampGitText(result.Staged)
	result.Work = clampGitText(result.Work)
	return result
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

	// seen keeps one chat projection per device so a reconnecting phone can
	// receive a delta against the thread it already has. touched orders the
	// map for eviction when more than maxChatSeenDevices devices connect.
	seen      map[string]deviceChatSeen
	seenSeq   uint64
	syncEpoch string

	publishMu    sync.Mutex
	lastChats    listCache
	lastRuns     listCache
	lastProjects listCache

	// sealFailures counts frames dropped when sealing returned nil, an
	// oversize plaintext or an exhausted nonce. The projection's byte
	// budgets keep normal traffic under the cap, so a nonzero value means
	// a producer exceeded them.
	sealFailures atomic.Uint64

	// connSeq gives each serveConn a short id for diagnostic logs.
	connSeq atomic.Uint64
}

type listCache struct {
	body  []byte
	frame []byte
}

// maxChatSeenDevices bounds the resume map. A phone normally reconnects from
// the same device ID, so sixteen entries cover a household many times over
// without letting stale devices pin memory forever.
const maxChatSeenDevices = 16

// deviceChatSeen is the last chat projection pushed to one device. delta is
// true once the device has identified itself as delta-aware by sending a
// non-empty sync_epoch; devices that never do keep receiving full snapshots.
type deviceChatSeen struct {
	chatID  string
	version uint64
	items   map[string]ChatItem
	delta   bool
	touched uint64
}

// New creates a server. Nothing is bound until Start.
func New(cfg Config, backend Backend, post func(func())) *Server {
	if cfg.ALPN == "" {
		cfg.ALPN = ALPN
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if post == nil {
		post = func(fn func()) { fn() }
	}
	epoch := cfg.SyncEpoch
	if epoch == "" {
		epoch = newSyncEpoch()
	}
	return &Server{
		cfg:            cfg,
		backend:        backend,
		post:           post,
		conns:          map[*conn]struct{}{},
		devices:        append([]Device(nil), cfg.Devices...),
		handshakeTimes: map[string][]time.Time{},
		seen:           map[string]deviceChatSeen{},
		syncEpoch:      epoch,
	}
}

// logf writes one diagnostic line through the configured logger, or drops it
// when none is configured. The logger owns serialization across goroutines.
func (s *Server) logf(format string, args ...any) {
	if s == nil || s.cfg.Logf == nil {
		return
	}
	s.cfg.Logf(format, args...)
}

// newSyncEpoch returns a random 8-byte hex token identifying this process.
func newSyncEpoch() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(buf[:])
}

// Start binds the QUIC listener and begins accepting connections.
func (s *Server) Start() error {
	if s == nil {
		return errors.New("remote: nil server")
	}
	s.mu.Lock()
	if s.ln != nil {
		s.mu.Unlock()
		s.logf("start failed: server already started")
		return errors.New("remote: server already started")
	}
	port := s.cfg.Port
	if port == 0 {
		port = DefaultPort
	}
	if port < MinPort || port > MaxPort {
		s.mu.Unlock()
		s.logf("start failed: port %d out of range", port)
		return fmt.Errorf("remote: port %d out of range", port)
	}
	if len(s.cfg.CertPEM) == 0 || len(s.cfg.KeyPEM) == 0 {
		s.mu.Unlock()
		s.logf("start failed: no certificate configured")
		return errors.New("remote: server has no certificate")
	}
	tlsConfig, err := NewTLSConfig(s.cfg.CertPEM, s.cfg.KeyPEM)
	if err != nil {
		s.mu.Unlock()
		s.logf("start failed: tls: %v", err)
		return err
	}
	tlsConfig.NextProtos = []string{s.cfg.ALPN}
	addr := s.cfg.Addr
	if addr == "" {
		addr = fmt.Sprintf(":%d", port)
	}
	ln, err := quic.ListenAddr(addr, tlsConfig, &quic.Config{
		HandshakeIdleTimeout: handshakeTimeout,
		MaxIdleTimeout:       120 * time.Second,
		KeepAlivePeriod:      10 * time.Second,
		MaxIncomingStreams:   1,
	})
	if err != nil {
		s.mu.Unlock()
		s.logf("start failed: listen %s: %v", addr, err)
		return err
	}
	s.ln = ln
	s.addr = ln.Addr()
	s.closed = false
	boundAddr := s.addr
	deviceCount := len(s.devices)
	s.mu.Unlock()
	s.logf("start: listening on %s devices=%d", boundAddr, deviceCount)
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
	s.logf("stop: closing listener and %d connections", len(conns))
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

// SealFailures reports frames dropped because sealing returned nil. It is a
// last-line diagnostic: the app's byte budgets should keep it at zero.
func (s *Server) SealFailures() uint64 {
	if s == nil {
		return 0
	}
	return s.sealFailures.Load()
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

	// A connection inserted before its handshake has no codec yet. Skipping
	// it leaves its resync flag set, so the first tick after readiness still
	// delivers the full lists; computing and caching them here would consume
	// the only resend it will ever ask for.
	ready := conns[:0]
	for _, c := range conns {
		if c.ready() {
			ready = append(ready, c)
		}
	}
	conns = ready
	if len(conns) == 0 {
		return
	}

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
			// Settings are cheap enough to read every tick; only a change
			// from what this connection last received becomes an event.
			// They go before the chat projection so a resync's extra settings
			// push never trails a chat.delta the client is merging.
			if settings, err := s.backend.ChatSettings(chatID); err == nil {
				c.pushSettings(chatID, settings, resync)
			}
			if chat, err := s.backend.Chat(chatID); err == nil && (resync || chat.Version != version) {
				c.setChat(chatID, chat.Version)
				s.pushChatUpdate(c, chatID, chat)
			}
		}
		c.publishTerminal(s.backend, now, resync)
		c.publishShell(s.backend, now, resync)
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

// maxListBodyBytes leaves room in one frame for the event envelope, the
// AEAD tag and the frame header before Seal's 1 MiB cap.
const maxListBodyBytes = MaxFrameSize - (64 << 10)

func (s *Server) listFrame(cache *listCache, name string, data any) ([]byte, bool) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	if len(raw) > maxListBodyBytes {
		data = trimListData(data, maxListBodyBytes)
		if raw, err = json.Marshal(data); err != nil {
			return nil, false
		}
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

// trimListData drops the oldest entries of an oversize list event until its
// body fits budget. Lists keep their newest entries; order is preserved.
func trimListData(data any, budget int) any {
	switch ev := data.(type) {
	case chatsEvent:
		ev.Chats = nonNilChats(trimOldest(ev.Chats, budget))
		return ev
	case runsEvent:
		ev.Runs = nonNilRuns(trimOldest(ev.Runs, budget))
		return ev
	case projectsEvent:
		ev.Projects = nonNilProjects(trimOldest(ev.Projects, budget))
		return ev
	}
	return data
}

// trimOldest returns the longest suffix whose JSON fits budget, always
// keeping at least the newest entry.
func trimOldest[T any](items []T, budget int) []T {
	total := 0
	start := len(items)
	for i := len(items) - 1; i >= 0; i-- {
		raw, err := json.Marshal(items[i])
		if err != nil {
			continue
		}
		size := len(raw) + 1
		if total+size > budget && start < len(items) {
			break
		}
		total += size
		start = i
	}
	return items[start:]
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
	closed := s.closed
	count := len(s.conns)
	s.mu.Unlock()
	if closed {
		s.logf("admit rejected: server closed ip=%s", ip)
		return false
	}
	if count >= maxConnections {
		s.logf("admit rejected: connection cap ip=%s conns=%d max=%d", ip, count, maxConnections)
		return false
	}
	if !s.allowHandshake(ip, time.Now()) {
		return false
	}
	s.logf("admitted ip=%s conns=%d", ip, count)
	return true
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
		attempts := len(kept)
		s.mu.Unlock()
		s.logf("admit rejected: rate limit ip=%s attempts=%d window=%s", ip, attempts, handshakeWindow)
		return false
	}
	s.handshakeTimes[ip] = append(kept, now)
	s.mu.Unlock()
	return true
}

// device resolves a hello's device id. When ok is false, reason names which
// condition rejected it: an unknown id or an expired pending pairing.
func (s *Server) device(id string) (Device, bool, string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.ID != id {
			continue
		}
		// A pairing QR that never completed a handshake is temporary. Once
		// the phone has connected, LastSeen is non-zero and the device stays
		// valid across restarts.
		if d.LastSeen == 0 && d.PairedAt > 0 &&
			now.Sub(time.UnixMilli(d.PairedAt)) > PendingPairingTTL {
			return Device{}, false, "expired pending pairing"
		}
		return d, true, ""
	}
	return Device{}, false, "unknown device id"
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

	// sendMu covers the codec and the seal+enqueue pair. Publish runs on the
	// UI thread while handleRequest runs on the socket goroutine; without
	// one lock around both, two Seal calls can take nonces in one order and
	// reach the queue in the other.
	sendMu sync.Mutex

	queue     chan []byte
	done      chan struct{}
	closeOnce sync.Once

	mu               sync.Mutex
	chatID           string
	chatVersion      uint64
	settingsSig      string
	runID            string
	resync           bool
	lastTerminalAt   time.Time
	lastTerminalText string

	// shellWatched mirrors the personal shell rather than a run terminal.
	// lastShellSig covers the status fields and lastShellText the screen, so
	// Publish can push only a real change.
	shellWatched  bool
	lastShellAt   time.Time
	lastShellSig  string
	lastShellText string
}

func (s *Server) serveConn(qconn *quic.Conn) {
	id := fmt.Sprintf("c%d", s.connSeq.Add(1))
	ip := connIPPString(qconn)
	s.logf("conn %s ip=%s: opened", id, ip)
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
		s.logf("conn %s ip=%s: rejected, server closed", id, ip)
		_ = qconn.CloseWithError(0, "")
		return
	}
	s.conns[c] = struct{}{}
	count := len(s.conns)
	s.mu.Unlock()
	s.logf("conn %s ip=%s: registered conns=%d", id, ip, count)
	defer func() {
		s.removeConn(c)
		c.close()
	}()

	// The whole pre-auth phase shares one deadline. AcceptStream otherwise
	// waits forever, letting a peer that never opens the stream hold one of
	// the eight slots.
	deadline := time.Now().Add(handshakeTimeout)
	ctx, cancel := context.WithDeadline(qconn.Context(), deadline)
	stream, err := qconn.AcceptStream(ctx)
	cancel()
	if err != nil {
		s.logf("conn %s ip=%s: accept stream: %v", id, ip, err)
		return
	}
	c.stream = stream

	_ = stream.SetReadDeadline(deadline)
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		s.logf("conn %s ip=%s: read hello: %v", id, ip, err)
		return
	}
	var hello helloMessage
	if err := json.Unmarshal(line, &hello); err != nil {
		s.logf("conn %s ip=%s: decode hello: %v", id, ip, err)
		return
	}
	if hello.T != "hello" || hello.V != ProtocolVersion {
		s.logf("conn %s ip=%s: unsupported hello type=%q version=%d", id, ip, hello.T, hello.V)
		return
	}
	device, ok, reason := s.device(hello.DeviceID)
	if !ok {
		s.logf("conn %s ip=%s: device %q rejected: %s", id, ip, hello.DeviceID, reason)
		return
	}
	nonce, err := base64.RawURLEncoding.DecodeString(hello.CNonce)
	if err != nil || len(nonce) != 32 {
		s.logf("conn %s ip=%s: bad nonce device=%q size=%d err=%v", id, ip, hello.DeviceID, len(nonce), err)
		return
	}
	proof, err := base64.RawURLEncoding.DecodeString(hello.Proof)
	if err != nil || len(proof) != 32 {
		s.logf("conn %s ip=%s: bad proof device=%q size=%d err=%v", id, ip, hello.DeviceID, len(proof), err)
		return
	}
	if !hmac.Equal(proof, HelloProof(device.PSK, hello.V, hello.DeviceID, hello.CNonce)) {
		s.logf("conn %s ip=%s: proof mismatch device=%q", id, ip, hello.DeviceID)
		return
	}

	sNonce, err := randomToken(32)
	if err != nil {
		s.logf("conn %s ip=%s: server nonce: %v", id, ip, err)
		return
	}
	welcome, err := json.Marshal(welcomeMessage{
		T:      "welcome",
		V:      ProtocolVersion,
		SNonce: sNonce,
		Proof:  base64.RawURLEncoding.EncodeToString(WelcomeProof(device.PSK, ProtocolVersion, hello.DeviceID, hello.CNonce, sNonce)),
	})
	if err != nil {
		s.logf("conn %s ip=%s: encode welcome: %v", id, ip, err)
		return
	}
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(welcome, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		s.logf("conn %s ip=%s: write welcome: %v", id, ip, err)
		return
	}

	c2s, s2c := SessionKeys(device.PSK, ProtocolVersion, hello.DeviceID, hello.CNonce, sNonce)
	c.setCodec(c2s, s2c)
	c.deviceID = device.ID
	c.deviceName = device.Name
	if hello.DeviceName != "" {
		c.deviceName = hello.DeviceName
	}
	s.touchDevice(device.ID)

	go c.writeLoop()
	helloEv := helloEvent{ServerVersion: ServerVersion, DeviceName: c.deviceName, SyncEpoch: s.syncEpoch}
	if s.cfg.Hosts != nil {
		helloEv.Hosts = s.cfg.Hosts()
	}
	c.pushEvent("hello", helloEv)
	s.logf("conn %s ip=%s: authenticated device=%q name=%q conns=%d", id, ip, c.deviceID, c.deviceName, s.Connected())

	for {
		frame, err := readWireFrame(stream)
		if err != nil {
			s.logf("conn %s ip=%s: read frame: %v", id, ip, err)
			return
		}
		plaintext, err := c.codec.Open(DirectionC2S, frame)
		if err != nil {
			s.logf("conn %s ip=%s: frame authentication: %v", id, ip, err)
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
		if c.qconn != nil {
			_ = c.qconn.CloseWithError(0, "")
		}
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
	// The frame is already sealed, so it cannot be dropped: the receiver
	// demands consecutive nonces and would reject every later frame. Close
	// the connection instead; the client reconnects and resyncs from a new
	// handshake.
	c.close()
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
	c.send(raw)
}

// setCodec installs the session keys. It runs under sendMu so Publish can
// never observe a half-initialized codec.
func (c *conn) setCodec(c2s, s2c []byte) {
	c.sendMu.Lock()
	c.codec = NewFrameCodec(c2s, s2c)
	c.sendMu.Unlock()
}

// ready reports whether the handshake installed the codec.
func (c *conn) ready() bool {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.codec != nil
}

// send seals a plaintext message and queues the frame in one critical
// section. Nonce order therefore equals queue order for every sender.
func (c *conn) send(raw []byte) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	codec := c.codec
	if codec == nil {
		return
	}
	frame := codec.Seal(DirectionS2C, raw)
	if frame == nil {
		if c.srv != nil {
			c.srv.sealFailures.Add(1)
		}
		return
	}
	c.enqueue(frame)
}

func (c *conn) respond(id int64, result any) {
	raw, err := json.Marshal(response{ID: id, OK: true, Result: result})
	if err != nil {
		return
	}
	c.send(raw)
}

func (c *conn) respondError(id int64, code, message string) {
	raw, err := json.Marshal(response{ID: id, OK: false, Error: &protocolError{Code: code, Message: message}})
	if err != nil {
		return
	}
	c.send(raw)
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

// pushSettings sends chat.settings when the projection differs from the one
// this connection last received, and stores the new signature. force pushes
// on a resync, where the client is expected to rebuild its whole view.
func (c *conn) pushSettings(chatID string, settings ChatSettings, force bool) {
	raw, err := json.Marshal(settings)
	if err != nil {
		return
	}
	sig := string(raw)
	c.mu.Lock()
	changed := force || c.settingsSig != sig
	if changed {
		c.settingsSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.settings", chatSettingsEvent{ChatID: chatID, Settings: settings})
	}
}

// clearSettings forgets the last settings projection, so a later open of the
// same chat pushes even if the values happen to match.
func (c *conn) clearSettings() {
	c.mu.Lock()
	c.settingsSig = ""
	c.mu.Unlock()
}

// pushChatOpen answers a chat.open. A client that echoes the matching server
// epoch and a version equal to the stored projection gets a delta; everyone
// else gets the full snapshot exactly as before.
func (s *Server) pushChatOpen(c *conn, chatID string, chat ChatSnapshot, haveVersion uint64, epoch string) {
	prev, seen := s.chatSeen(c.deviceID, chatID)
	capable := epoch != "" || (seen && prev.delta)
	if haveVersion != 0 && epoch != "" && epoch == s.syncEpoch && seen && prev.version == haveVersion {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(c.deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
	})
	s.rememberChat(c.deviceID, chatID, chat, capable)
}

// pushChatUpdate is Publish's chat branch. Devices that have identified as
// delta-aware receive a delta from their stored projection; clients that
// never sent a sync epoch keep receiving full snapshots.
func (s *Server) pushChatUpdate(c *conn, chatID string, chat ChatSnapshot) {
	if prev, ok := s.chatSeen(c.deviceID, chatID); ok && prev.delta {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(c.deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
	})
	// The false capability is merged with the stored one, so a device that
	// already proved it understands deltas stays eligible.
	s.rememberChat(c.deviceID, chatID, chat, false)
}

// pushChatDelta sends an incremental update when it fits one frame, and
// reports whether it did. An oversize delta falls back to the full event,
// which is what the old protocol sent on every change.
func (s *Server) pushChatDelta(c *conn, chatID string, prev deviceChatSeen, chat ChatSnapshot) bool {
	delta := buildChatDelta(chatID, prev, chat)
	raw, err := json.Marshal(delta)
	if err != nil || len(raw) > maxListBodyBytes {
		return false
	}
	c.pushEvent("chat.delta", delta)
	return true
}

// buildChatDelta compares the stored projection with the current snapshot.
// Missing IDs are only removals when the snapshot is complete: with a
// truncated tail they simply fell out of the window.
func buildChatDelta(chatID string, prev deviceChatSeen, chat ChatSnapshot) chatDeltaEvent {
	delta := chatDeltaEvent{
		ChatID:      chatID,
		BaseVersion: prev.version,
		Version:     chat.Version,
		Upsert:      []ChatItem{},
	}
	current := make(map[string]ChatItem, len(chat.Items))
	overlap := 0
	for _, item := range chat.Items {
		current[item.ID] = item
		if _, ok := prev.items[item.ID]; ok {
			overlap++
		}
	}

	// Fewer than half the current IDs were known: the client is looking at a
	// different slice of history, so replace the thread rather than append.
	reset := len(chat.Items) > 0 && overlap*2 < len(chat.Items)
	if reset {
		delta.Reset = true
		delta.Upsert = nonNilItems(chat.Items)
	} else {
		for _, item := range chat.Items {
			if old, ok := prev.items[item.ID]; !ok || !chatItemsEqual(old, item) {
				delta.Upsert = append(delta.Upsert, item)
			}
		}
	}
	if !chat.Truncated || reset {
		for id := range prev.items {
			if _, ok := current[id]; !ok {
				delta.Remove = append(delta.Remove, id)
			}
		}
		sort.Strings(delta.Remove)
	}
	return delta
}

// chatItemsEqual compares two projections. ChatItem holds a slice, so it is
// no longer comparable as a whole; every scalar field is checked here.
func chatItemsEqual(a, b ChatItem) bool {
	if a.ID != b.ID || a.Kind != b.Kind || a.Text != b.Text || a.RunID != b.RunID ||
		a.ToolName != b.ToolName || a.ToolDetail != b.ToolDetail || a.ToolSummary != b.ToolSummary ||
		a.ToolDone != b.ToolDone || a.ToolOK != b.ToolOK || a.ToolUnknown != b.ToolUnknown ||
		a.PermissionID != b.PermissionID || a.PermissionState != b.PermissionState ||
		a.PermissionNote != b.PermissionNote || a.PermissionError != b.PermissionError ||
		a.HasImages != b.HasImages {
		return false
	}
	if len(a.Images) != len(b.Images) {
		return false
	}
	for i := range a.Images {
		if a.Images[i] != b.Images[i] {
			return false
		}
	}
	return true
}

// chatSeen returns the projection last pushed to a device for this chat.
func (s *Server) chatSeen(deviceID, chatID string) (deviceChatSeen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen, ok := s.seen[deviceID]
	if !ok || seen.chatID != chatID {
		return deviceChatSeen{}, false
	}
	return seen, true
}

// rememberChat stores the projection just sent. The map is capped so a long
// tail of abandoned device IDs cannot grow it without bound.
func (s *Server) rememberChat(deviceID, chatID string, chat ChatSnapshot, delta bool) {
	items := make(map[string]ChatItem, len(chat.Items))
	for _, item := range chat.Items {
		items[item.ID] = item
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.seen[deviceID]
	if exists && old.chatID == chatID && old.version > chat.Version {
		// A slower sender finished after a newer projection was stored.
		return
	}
	delta = delta || old.delta
	if !exists && len(s.seen) >= maxChatSeenDevices {
		s.evictOldestSeenLocked()
	}
	s.seenSeq++
	s.seen[deviceID] = deviceChatSeen{
		chatID:  chatID,
		version: chat.Version,
		items:   items,
		delta:   delta,
		touched: s.seenSeq,
	}
}

func (s *Server) evictOldestSeenLocked() {
	var oldestID string
	var oldest uint64
	found := false
	for id, seen := range s.seen {
		if !found || seen.touched < oldest {
			oldestID = id
			oldest = seen.touched
			found = true
		}
	}
	if found {
		delete(s.seen, oldestID)
	}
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

// shellStatusSig identifies the non-text part of a shell projection, so a
// Publish tick can tell a real state change from a repeated reading.
func shellStatusSig(status ShellStatusResult) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%t",
		status.State, status.Status, status.Host, status.Cwd, status.Running)
}

// setShellWatch marks this connection as mirroring the personal shell. The
// watch response just carried the current projection, so a resync push right
// after it would only repeat bytes the client already has.
func (c *conn) setShellWatch(shell ShellTextResult) {
	c.mu.Lock()
	c.shellWatched = true
	c.lastShellAt = time.Now()
	c.lastShellSig = shellStatusSig(shell.ShellStatusResult)
	c.lastShellText = shell.Text
	c.mu.Unlock()
}

func (c *conn) clearShellWatch() {
	c.mu.Lock()
	c.shellWatched = false
	c.lastShellSig = ""
	c.lastShellText = ""
	c.mu.Unlock()
}

// publishShell pushes the personal shell projection when it changed since
// this connection's last event, at most once per shellPushInterval. It never
// touches the run terminal subscription.
func (c *conn) publishShell(backend Backend, now time.Time, resync bool) {
	c.mu.Lock()
	watched := c.shellWatched
	due := resync || now.Sub(c.lastShellAt) >= shellPushInterval
	c.mu.Unlock()
	if !watched || !due {
		return
	}
	shell := backend.ShellText()
	sig := shellStatusSig(shell.ShellStatusResult)
	c.mu.Lock()
	changed := shell.Text != c.lastShellText || sig != c.lastShellSig
	c.lastShellAt = now
	if changed {
		c.lastShellText = shell.Text
		c.lastShellSig = sig
	}
	c.mu.Unlock()
	if changed || resync {
		c.pushEvent("shell", shell)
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
			ChatID      string `json:"chat_id"`
			HaveVersion uint64 `json:"have_version"`
			SyncEpoch   string `json:"sync_epoch"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var snapshot ChatSnapshot
		var settings ChatSettings
		var settingsErr error
		var callErr error
		if !s.callUI(func() {
			if err := s.backend.SubscribeChat(params.ChatID); err != nil {
				callErr = err
				return
			}
			snapshot, callErr = s.backend.Chat(params.ChatID)
			if callErr != nil {
				return
			}
			settings, settingsErr = s.backend.ChatSettings(params.ChatID)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.setChat(params.ChatID, snapshot.Version)
		c.clearSettings()
		c.respond(req.ID, map[string]any{})
		s.pushChatOpen(c, params.ChatID, snapshot, params.HaveVersion, params.SyncEpoch)
		if settingsErr == nil {
			c.pushSettings(params.ChatID, settings, true)
		}

	case "chat.close":
		c.setChat("", 0)
		c.clearSettings()
		c.respond(req.ID, map[string]any{})

	case "chat.send":
		var params struct {
			ChatID string            `json:"chat_id"`
			Text   string            `json:"text"`
			Images []ChatImageUpload `json:"images"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		if msg := chatSendError(params.Text, params.Images); msg != "" {
			c.respondError(req.ID, "bad_request", msg)
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.Send(params.ChatID, params.Text, params.Images) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.settings":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var settings ChatSettings
		var callErr error
		if !s.callUI(func() { settings, callErr = s.backend.ChatSettings(params.ChatID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, settings)

	case "chat.set_model", "chat.set_effort", "chat.set_permission":
		var params struct {
			ChatID string `json:"chat_id"`
			Value  string `json:"value"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var setter func(chatID, value string) error
		switch req.Method {
		case "chat.set_model":
			setter = s.backend.SetChatModel
		case "chat.set_effort":
			if !validEffortValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown effort")
				return
			}
			setter = s.backend.SetChatEffort
		default:
			if !validPermissionModeValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown permission mode")
				return
			}
			setter = s.backend.SetChatPermission
		}
		var settings ChatSettings
		var callErr error
		if !s.callUI(func() {
			if err := setter(params.ChatID, params.Value); err != nil {
				callErr = err
				return
			}
			settings, callErr = s.backend.ChatSettings(params.ChatID)
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, settings)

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

	case "terminal.keys":
		var params struct {
			RunID string   `json:"run_id"`
			Keys  []string `json:"keys"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return
		}
		if !validRunKeys(params.Keys) {
			c.respondError(req.ID, "bad_request", "keys must be named terminal keys")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.SendRunKeys(params.RunID, params.Keys) }) {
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

	case "shell.status":
		var status ShellStatusResult
		if !s.callUI(func() { status = s.backend.ShellState() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		c.respond(req.ID, status)

	case "shell.start", "shell.restart":
		var status ShellStatusResult
		var callErr error
		if !s.callUI(func() {
			if req.Method == "shell.start" {
				callErr = s.backend.ShellStart()
			} else {
				callErr = s.backend.ShellRestart()
			}
			if callErr == nil {
				status = s.backend.ShellState()
			}
		}) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, status)

	case "shell.watch":
		var shell ShellTextResult
		if !s.callUI(func() { shell = s.backend.ShellText() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		c.setShellWatch(shell)
		c.respond(req.ID, shell)

	case "shell.unwatch":
		c.clearShellWatch()
		c.respond(req.ID, map[string]any{})

	case "shell.input":
		var params struct {
			Text  string `json:"text"`
			Enter bool   `json:"enter"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		if len(params.Text) > MaxShellInputBytes {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("text exceeds %d KiB", MaxShellInputBytes>>10))
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.ShellInput(params.Text, params.Enter) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "shell.keys":
		var params struct {
			Keys []string `json:"keys"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !validRunKeys(params.Keys) {
			c.respondError(req.ID, "bad_request", "keys must be named terminal keys")
			return
		}
		var callErr error
		if !s.callUI(func() { callErr = s.backend.ShellKeys(params.Keys) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "git.status":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			c.respondError(req.ID, "bad_request", "project_id required")
			return
		}
		// Git reads may block for tens of seconds. The goroutine keeps the
		// read loop free to answer chat requests on this connection; sendMu
		// serializes the response with every other push.
		go func() {
			result, err := s.backend.GitStatus(params.ProjectID)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			c.respond(req.ID, nonNilGitStatus(result))
		}()

	case "git.diff":
		var params struct {
			ProjectID string   `json:"project_id"`
			Entry     GitEntry `json:"entry"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			c.respondError(req.ID, "bad_request", "project_id required")
			return
		}
		go func() {
			result, err := s.backend.GitDiff(params.ProjectID, params.Entry)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			c.respond(req.ID, clampGitDiffResult(result))
		}()

	case "chat.image":
		var params struct {
			ChatID string `json:"chat_id"`
			ItemID string `json:"item_id"`
			Index  int    `json:"index"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			params.ItemID == "" || params.Index < 0 {
			c.respondError(req.ID, "bad_request", "chat_id, item_id and index required")
			return
		}
		// A file read and a possible re-encode can take a moment. The
		// goroutine keeps the read loop answering chat requests, exactly
		// like the Git reads; sendMu still serializes the response.
		go func() {
			result, err := s.backend.ChatImage(params.ChatID, params.ItemID, params.Index)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			// The backend owns the 600 KiB budget; this second guard keeps
			// one misbehaving implementation from producing a frame Seal
			// would silently drop.
			if len(result.Data) > MaxChatImageBytes {
				c.respondError(req.ID, errorCode(ErrUnsupported), "image exceeds the frame budget")
				return
			}
			raw, err := json.Marshal(response{ID: req.ID, OK: true, Result: result})
			if err != nil || len(raw)+aeadTagSize > MaxFrameSize {
				c.respondError(req.ID, errorCode(ErrUnsupported), "image response exceeds one frame")
				return
			}
			c.send(raw)
		}()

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
