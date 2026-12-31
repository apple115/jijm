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
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"jijm/internal/core"
	"jijm/internal/model"
)

const (
	maxHandshakeLine = 4 << 10

	maxConnections = 32
	sendQueueSize  = 256

	maxHandshakeAttempts = 30
	handshakeWindow      = time.Minute

	maxIncomingStreams  = 64
	maxTunnelStreams    = 64
	maxTunnelHandshakes = 120

	nonceReplayLimit = 64
	nonceReplayTTL   = 10 * time.Minute

	tunnelDialTimeout = 10 * time.Second
)

var (
	uiCallTimeout = 10 * time.Second

	handshakeTimeout = 5 * time.Second

	terminalPushInterval = time.Second

	shellPushInterval = 500 * time.Millisecond

	shellFrameInterval = 50 * time.Millisecond

	syncReplyQueueBytes = 64 << 20
)

const syncReplyPageBytes = 384 << 10

type Config = core.RemoteConfig

type PublishSource interface {
	Snapshot() Snapshot
	Chat(chatID string) (ChatSnapshot, error)
	ChatSettings(chatID string) (ChatSettings, error)
	Terminal(runID string) (TerminalText, bool)
	RequestTerminal(runID string)
	ShellState() ShellStatusResult
	ShellText() ShellTextResult
}

type publishFrames interface {
	Frame(connID, runID string) (ShellFrame, bool)
}

type Backend = core.Backend

type SyncPolicyBackend = core.SyncPolicyBackend

type ConcurrentSyncBackend = core.ConcurrentSyncBackend

type WorkspaceIdentityProvider interface {
	WorkspaceIdentity() (workspaceID, hostID, hostKind string)
}

type BotBackend = core.BotBackend

type BotMemoryEditor interface {
	EditBotMemory(BotMemoryEdit, bool) (BotMemorySaved, error)
}

type BotRenamer = model.BotRenamer

type BotCreator interface {
	CreateProjectBot(projectID, name, instructions, model string) (BotCreateResult, error)
}

type BotOwnerSetter interface {
	SetBotOwner(projectID, homeID, botID string) (BotOwnerResult, error)
}

type BotDeleter interface {
	DeleteBot(homeID, botID string) (BotDeleteResult, error)
}

type NewChatSettings = model.NewChatSettings

type NewChatParams = model.NewChatParams

type ClientChatCreator interface {
	CreateChat(params NewChatParams) (string, error)
}

type ChatCommandsBackend = core.ChatCommandsBackend

type ProjectCommandsBackend = core.ProjectCommandsBackend

type ChatBtwBackend = core.ChatBtwBackend

type ChatAgentStatusBackend = core.ChatAgentStatusBackend

type ChatVersionBackend = core.ChatVersionBackend

type chatCaptureBackend interface {
	CaptureChat(chatID string) (ChatSnapshot, func([]ChatItem), error)
}

type ChatFileBackend = core.ChatFileBackend

type ChatReadBackend = core.ChatReadBackend

type ChatDocDeleteBackend = core.ChatDocDeleteBackend

type ChatDocBackend = core.ChatDocBackend

type ShellBackend = core.ShellBackend

type RunTerminalBackend = core.RunTerminalBackend

type Server struct {
	casting atomic.Pointer[conn]
	cfg     Config
	backend Backend
	sshLogs SSHLogsPort
	post    func(func())

	mu   sync.Mutex
	ln   *quic.Listener
	addr net.Addr

	localLn     *localListener
	localUID    atomic.Uint32
	conns       map[*conn]struct{}
	connChanges chan struct{}

	quicConns            map[*quic.Conn]struct{}
	tunnels              map[*tunnelConn]struct{}
	tunnelTimes          map[string][]time.Time
	tunnelStreamLimit    int
	tunnelHandshakeLimit int
	incomingStreamLimit  int
	handshakeTimeout     time.Duration
	previewProxies       *previewProxyManager
	previewBindIP        string
	devices              []Device
	handshakeTimes       map[string][]time.Time
	nonces               map[string][]nonceRecord
	sentClientMsgs       map[string]time.Time
	closed               bool

	seen      map[seenKey]deviceChatSeen
	seenSeq   uint64
	syncEpoch string

	publishMu    sync.Mutex
	lastChats    listCache
	lastRuns     listCache
	lastProjects listCache

	sealFailures atomic.Uint64

	connSeq atomic.Uint64

	legacySingleStream bool
}

type listCache struct {
	body  []byte
	frame []byte
}

const maxChatSeenDevices = 16

const maxChatSeenChats = 4

type seenKey struct {
	deviceID string
	chatID   string
}

type deviceChatSeen struct {
	version          uint64
	acked            uint64
	ackSeen          bool
	items            []ChatItem
	truncated        bool
	delta            bool
	touched          uint64
	observedRepo     string
	observedWorktree string
	observedRev      uint64
}

func (s *Server) WithSSHLogs(port SSHLogsPort) *Server {
	s.sshLogs = port
	return s
}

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
		connChanges:    make(chan struct{}, 1),
		previewProxies: newPreviewProxyManager(),
		devices:        append([]Device(nil), cfg.Devices...),
		handshakeTimes: map[string][]time.Time{},
		nonces:         map[string][]nonceRecord{},
		seen:           map[seenKey]deviceChatSeen{},
		syncEpoch:      epoch,
	}
}

func (s *Server) logf(format string, args ...any) {
	if s == nil || s.cfg.Logf == nil {
		return
	}
	s.cfg.Logf(format, args...)
}

func newSyncEpoch() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(buf[:])
}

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
	streamLimit := s.incomingStreamLimit
	if streamLimit <= 0 {
		streamLimit = maxIncomingStreams
	}
	ln, err := quic.ListenAddr(addr, tlsConfig, &quic.Config{
		HandshakeIdleTimeout: s.handshakeWindow(),
		MaxIdleTimeout:       120 * time.Second,
		KeepAlivePeriod:      10 * time.Second,
		MaxIncomingStreams:   int64(streamLimit),
		EnableDatagrams:      true,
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
	transports := make([]*quic.Conn, 0, len(s.quicConns))
	for qconn := range s.quicConns {
		transports = append(transports, qconn)
	}
	s.quicConns = nil
	tunnels := make([]*tunnelConn, 0, len(s.tunnels))
	for t := range s.tunnels {
		tunnels = append(tunnels, t)
	}
	s.tunnels = nil
	localLn := s.localLn
	s.localLn = nil
	s.mu.Unlock()
	s.logf("stop: closing listener, %d connections and %d transports", len(conns), len(transports))
	if ln != nil {
		_ = ln.Close()
	}
	if localLn != nil {
		_ = localLn.Close()
	}
	for _, c := range conns {
		c.close()
	}

	for _, qconn := range transports {
		_ = qconn.CloseWithError(0, "")
	}
	for _, t := range tunnels {
		t.close()
	}
	s.previewProxies.Close()
}

func (s *Server) Addr() net.Addr {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func (s *Server) Connected() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

func (s *Server) ConnectionChanges() <-chan struct{} { return s.connChanges }

func (s *Server) signalConnectionChange() {
	select {
	case s.connChanges <- struct{}{}:
	default:
	}
}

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
	for id := range s.nonces {
		if !keep[id] {
			delete(s.nonces, id)
		}
	}
	for id := range s.tunnelTimes {
		if !keep[id] {
			delete(s.tunnelTimes, id)
		}
	}
	var dropped []*conn
	for c := range s.conns {
		if id := c.authenticatedDeviceID(); id != "" && !keep[id] {
			dropped = append(dropped, c)
		}
	}
	var droppedTunnels []*tunnelConn
	for t := range s.tunnels {
		if !keep[t.deviceID] {
			droppedTunnels = append(droppedTunnels, t)
			delete(s.tunnels, t)
		}
	}
	s.mu.Unlock()
	for _, c := range dropped {
		c.close()
	}
	for _, t := range droppedTunnels {
		t.close()
	}
	if len(next) == 0 {
		s.previewProxies.CloseAll()
	}
}

func (s *Server) SealFailures() uint64 {
	if s == nil {
		return 0
	}
	return s.sealFailures.Load()
}

func (s *Server) SetRelay(relayURL, room string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.cfg.RelayURL = relayURL
	s.cfg.Room = room
	s.mu.Unlock()
}

func (s *Server) relayEndpoint() (relayURL, room string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.RelayURL, s.cfg.Room
}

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
	relayURL, room := s.cfg.RelayURL, s.cfg.Room
	workspaceID, hostID, hostKind := s.cfg.WorkspaceID, s.cfg.HostID, s.cfg.HostKind
	s.mu.Unlock()
	if !found {
		return "", fmt.Errorf("remote: unknown device %q", deviceID)
	}

	if provider, ok := s.backend.(WorkspaceIdentityProvider); ok {
		if liveID, liveHost, liveKind := provider.WorkspaceIdentity(); liveID != "" {
			workspaceID, hostID, hostKind = liveID, liveHost, liveKind
		}
	}
	fingerprint, err := CertificateFingerprint(certPEM)
	if err != nil {
		return "", err
	}
	return PairingURI(Pairing{
		Version:         ProtocolVersion,
		DeviceID:        deviceID,
		DeviceName:      deviceName,
		HostName:        core.LocalHostname(),
		CertFingerprint: fingerprint,
		PSK:             device.PSK,
		Port:            port,
		Hosts:           hosts,
		Relay:           relayURL,
		Room:            room,
		WorkspaceID:     workspaceID,
		HostID:          hostID,
		HostKind:        hostKind,
	})
}

func (s *Server) Publish() {
	s.FlushPublish(s.CollectPublish())
}

type PublishBatch struct {
	now      time.Time
	snapshot Snapshot
	targets  []publishTarget
}

type chatSubscription struct {
	id         string
	version    uint64
	generation uint64
}

type publishTarget struct {
	conn          *conn
	resync        bool
	watch         chatSubscription
	settings      *ChatSettings
	commands      *ChatCommandsResult
	btw           *ChatBtwState
	agentStatus   *ChatAgentStatus
	chat          *ChatSnapshot
	resolveImages func([]ChatItem)
	terminal      *terminalPublish
	shell         *shellPublish
	frames        []framePublish
}

type terminalPublish struct {
	runID  string
	text   TerminalText
	resync bool
}

type shellPublish struct {
	shell    ShellTextResult
	resync   bool
	attached bool
}

type terminalAttachment struct {
	runID       string
	lastFrameAt time.Time
}

type framePublish struct {
	attachment *terminalAttachment
	frame      ShellFrame
}

func (s *Server) NotifiesDeviceSeen() bool { return s.cfg.OnDeviceSeen != nil }

func (s *Server) CollectPublish() core.PublishBatch {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.backend == nil || len(s.conns) == 0 {
		s.mu.Unlock()
		return nil
	}
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	backend := s.backend
	s.mu.Unlock()

	ready := conns[:0]
	for _, c := range conns {
		if c.ready() {
			ready = append(ready, c)
		}
	}
	conns = ready
	if len(conns) == 0 {
		return nil
	}

	batch := &PublishBatch{now: time.Now(), snapshot: backend.Snapshot()}
	commandsBackend, _ := backend.(interface {
		ChatCommandsSnapshot(string) (ChatCommandsResult, error)
	})
	btwBackend, _ := backend.(interface {
		ChatBtwSnapshot(string) (ChatBtwState, error)
	})
	agentStatusBackend, _ := backend.(interface {
		ChatAgentStatusSnapshot(string) (ChatAgentStatus, error)
	})
	frames, _ := backend.(publishFrames)
	if frames == nil {
		frames, _ = TerminalSessions(backend)
	}
	batch.targets = make([]publishTarget, 0, len(conns))
	for _, c := range conns {
		t := publishTarget{conn: c, resync: c.takeResync(), watch: c.chatState()}
		if chatID := t.watch.id; chatID != "" {
			if settings, err := backend.ChatSettings(chatID); err == nil {
				t.settings = &settings
			}
			if commandsBackend != nil {
				if commands, err := commandsBackend.ChatCommandsSnapshot(chatID); err == nil {
					t.commands = &commands
				}
			}
			if btwBackend != nil {
				if btw, err := btwBackend.ChatBtwSnapshot(chatID); err == nil {
					t.btw = &btw
				}
			}
			if agentStatusBackend != nil {
				if st, err := agentStatusBackend.ChatAgentStatusSnapshot(chatID); err == nil {
					t.agentStatus = &st
				}
			}
			if t.resync || !chatVersionUnchanged(backend, chatID, t.watch.version) {
				if chat, resolveImages, err := captureChat(backend, chatID); err == nil && (t.resync || chat.Version != t.watch.version) {
					t.chat = &chat
					t.resolveImages = resolveImages
				}
			}
		}
		t.terminal = c.collectTerminal(backend, batch.now, t.resync)
		t.shell = c.collectShell(backend, batch.now, t.resync)
		if frames != nil {
			t.frames = c.collectTerminalFrames(frames, batch.now)
		}
		batch.targets = append(batch.targets, t)
	}
	return batch
}

func (s *Server) FlushPublish(pb core.PublishBatch) {
	if s == nil || pb == nil {
		return
	}
	batch, _ := pb.(*PublishBatch)
	if batch == nil {
		return
	}
	snapshot := batch.snapshot
	chatsFrame, chatsChanged := s.listFrame(&s.lastChats, "chats", chatsEvent{
		Version: snapshot.Version, Chats: nonNilChats(snapshot.Chats),
	})
	runsFrame, runsChanged := s.listFrame(&s.lastRuns, "runs", runsEvent{
		Version: snapshot.Version, Runs: nonNilRuns(snapshot.Runs),
	})
	projectsFrame, projectsChanged := s.listFrame(&s.lastProjects, "projects", projectsEvent{
		Version: snapshot.Version, Projects: nonNilProjects(snapshot.Projects),
	})
	for _, t := range batch.targets {
		c := t.conn
		if t.resync || chatsChanged {
			c.pushRaw(chatsFrame)
		}
		if t.resync || runsChanged {
			c.pushRaw(runsFrame)
		}
		if t.resync || projectsChanged {
			c.pushRaw(projectsFrame)
		}
		s.flushChat(t)
		c.flushTerminal(t.terminal, batch.now)
		c.flushShell(t.shell, batch.now)
		for _, frame := range t.frames {
			c.flushTerminalFrame(frame)
		}
	}
}

func (s *Server) flushChat(t publishTarget) {
	if t.watch.id == "" {
		return
	}
	c := t.conn
	chatID := t.watch.id
	var chat ChatSnapshot
	if t.chat != nil {
		chat = completeChatSnapshot(chatID, *t.chat, t.resolveImages)
	}
	c.chatSendMu.Lock()
	defer c.chatSendMu.Unlock()
	if c.chatState() != t.watch {
		return
	}
	if t.settings != nil {
		c.pushSettings(chatID, *t.settings, t.resync)
	}
	if t.commands != nil {
		c.pushChatCommands(chatID, *t.commands, t.resync)
	}
	if t.btw != nil {
		c.pushChatBtw(chatID, *t.btw, t.resync)
	}
	if t.agentStatus != nil {
		c.pushChatAgentStatus(chatID, *t.agentStatus, t.resync)
	}
	if t.chat != nil {
		s.pushChatUpdate(c, chatID, chat)
		c.mu.Lock()
		c.chatWatch.version = chat.Version
		c.mu.Unlock()
	}
}

func (c *conn) collectTerminal(backend PublishSource, now time.Time, resync bool) *terminalPublish {
	c.mu.Lock()
	runID := c.runID
	due := resync || now.Sub(c.lastTerminalAt) >= terminalPushInterval
	c.mu.Unlock()
	if runID == "" || !due {
		return nil
	}
	backend.RequestTerminal(runID)
	text, _ := backend.Terminal(runID)
	return &terminalPublish{runID: runID, text: text, resync: resync}
}

func (c *conn) flushTerminal(p *terminalPublish, now time.Time) {
	if p == nil {
		return
	}
	c.mu.Lock()
	c.lastTerminalAt = now
	changed := p.text.Text != c.lastTerminalText
	if changed {
		c.lastTerminalText = p.text.Text
	}
	c.mu.Unlock()
	if changed || p.resync {
		c.pushEvent("terminal", terminalEvent{RunID: p.runID, TerminalText: p.text})
	}
}

func (c *conn) collectShell(backend PublishSource, now time.Time, resync bool) *shellPublish {
	c.mu.Lock()
	watched := c.shellWatched
	_, attached := c.termAttached[shellRunID]
	due := resync || now.Sub(c.lastShellAt) >= shellPushInterval
	c.mu.Unlock()
	if !watched || !due {
		return nil
	}
	var shell ShellTextResult
	if attached {
		shell.ShellStatusResult = backend.ShellState()
		shell.AtMS = now.UnixMilli()
	} else {
		shell = backend.ShellText()
	}
	return &shellPublish{shell: shell, resync: resync, attached: attached}
}

func (c *conn) flushShell(p *shellPublish, now time.Time) {
	if p == nil {
		return
	}
	sig := shellStatusSig(p.shell.ShellStatusResult)
	c.mu.Lock()
	changed := sig != c.lastShellSig
	if !p.attached {
		changed = changed || p.shell.Text != c.lastShellText
	}
	c.lastShellAt = now
	if changed {
		c.lastShellText = p.shell.Text
		c.lastShellSig = sig
	}
	c.mu.Unlock()
	if changed || p.resync {
		c.pushEvent("shell", p.shell)
	}
}

func (c *conn) collectTerminalFrames(sessions publishFrames, now time.Time) []framePublish {
	due := c.dueTerminalAttachments(now)
	if len(due) == 0 {
		return nil
	}
	frames := make([]framePublish, 0, len(due))
	for _, attachment := range due {
		frame, ok := sessions.Frame(c.id, attachment.runID)
		if ok {
			frames = append(frames, framePublish{attachment: attachment, frame: frame})
		}
	}
	return frames
}

func (c *conn) flushTerminalFrame(frame framePublish) {
	c.mu.Lock()
	defer c.mu.Unlock()
	runID := frame.attachment.runID
	if c.termAttached[runID] == frame.attachment {
		c.pushTerminalFrame(runID, frame.frame)
	}
}

func chatVersionUnchanged(backend PublishSource, chatID string, version uint64) bool {
	vb, ok := backend.(ChatVersionBackend)
	return ok && vb.ChatVersion(chatID) == version
}

func (s *Server) PushBlobWanted(deviceID string, ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	event := blobWantedEvent{IDs: append([]string(nil), ids...)}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		if deviceID != "" && !c.wantsBlobEvent(deviceID) {
			continue
		}
		c.pushEvent("blob.wanted", event)
	}
}

func (c *conn) wantsBlobEvent(deviceID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deviceID == deviceID || c.docDeviceID == deviceID
}

func (c *conn) authenticatedDeviceID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deviceID
}

func (c *conn) announcedDocDeviceID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.docDeviceID
}

func (s *Server) authenticateConn(c *conn, device Device, name string) bool {
	s.mu.Lock()
	paired := false
	for _, d := range s.devices {
		if d.ID == device.ID {
			paired = true
			break
		}
	}
	if paired {
		c.mu.Lock()
		c.deviceID = device.ID
		c.deviceName = name
		c.mu.Unlock()
	}
	s.mu.Unlock()
	if !paired {
		c.close()
	}
	return paired
}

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

const maxEventBodyBytes = MaxFrameSize - (64 << 10)

func (s *Server) listFrame(cache *listCache, name string, data any) ([]byte, bool) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	if len(raw) > maxEventBodyBytes {
		data = trimListData(data, maxEventBodyBytes)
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

func completeChatSnapshot(chatID string, chat ChatSnapshot, resolveImages func([]ChatItem)) ChatSnapshot {
	if resolveImages != nil {
		chat.Items = slices.Clone(chat.Items)
		resolveImages(chat.Items)
	}
	envelope, _ := json.Marshal(chatEvent{ChatID: chatID, Version: chat.Version, Items: []ChatItem{}, Truncated: true})
	items := trimOldest(chat.Items, maxEventBodyBytes-len(envelope)-1)
	chat.Truncated = chat.Truncated || len(items) < len(chat.Items)
	chat.Items = items
	return chat
}

func trimOldest[T any](items []T, budget int) []T {
	if budget <= 0 {
		return items[len(items):]
	}
	kept := make([]T, 0, len(items))
	total := 0
	for i := len(items) - 1; i >= 0; i-- {
		raw, err := json.Marshal(items[i])
		if err != nil {
			continue
		}
		size := len(raw) + 1
		if size > budget {
			continue
		}
		if total+size > budget {
			break
		}
		total += size
		kept = append(kept, items[i])
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept
}

func (s *Server) acceptLoop(ln *quic.Listener) {
	for {
		qconn, err := ln.Accept(context.Background())
		if err != nil {
			return
		}
		go s.serveQUICConn(qconn)
	}
}

func (s *Server) handshakeWindow() time.Duration {
	if s != nil && s.handshakeTimeout > 0 {
		return s.handshakeTimeout
	}
	return handshakeTimeout
}

func (s *Server) serveQUICConn(qconn *quic.Conn) {
	ip := connIPPString(qconn)

	var firstStream atomic.Pointer[quic.Stream]
	first := s.newConn(nil, ip, func() {
		if stream := firstStream.Load(); stream != nil {
			cancelQUICStream(stream)
			return
		}
		_ = qconn.CloseWithError(0, "")
	}, false)
	s.trackQUICConn(qconn)
	defer s.untrackQUICConn(qconn)

	deadline := time.Now().Add(s.handshakeWindow())
	ctx, cancel := context.WithDeadline(qconn.Context(), deadline)
	stream, err := qconn.AcceptStream(ctx)
	cancel()
	if err != nil {
		s.logf("conn %s ip=%s: accept stream: %v", first.id, ip, err)
		first.close()
		return
	}
	firstStream.Store(stream)
	first.stream = stream
	first.qconn = qconn

	hello, ok := s.readHello(first, deadline)
	switch {
	case ok && hello.Tunnel != nil:
		if _, auth := s.tunnelHelloAuth(hello); !auth {
			s.allowHandshake(ip, time.Now())
			first.close()
		} else {
			go s.serveTunnelStream(first, hello, deadline)
		}
	default:
		if !s.admit(ip) {
			_ = qconn.CloseWithError(0, "rejected")
			return
		}
		if !s.registerConn(first) {
			first.close()
			return
		}
		go func() {
			defer s.finishConn(first)
			if ok {
				s.serveHello(first, hello, deadline)
			}
		}()
	}

	for {
		stream, err := qconn.AcceptStream(qconn.Context())
		if err != nil {
			return
		}
		extra := stream
		c := s.newConn(extra, ip, func() { cancelQUICStream(extra) }, false)
		c.qconn = qconn
		go s.serveExtraStream(c)
	}
}

func (s *Server) serveExtraStream(c *conn) {
	deadline := time.Now().Add(handshakeTimeout)
	hello, ok := s.readHello(c, deadline)
	if ok && hello.Tunnel != nil {
		if _, auth := s.tunnelHelloAuth(hello); !auth {
			s.allowHandshake(c.remoteAddr, time.Now())
			c.close()
			return
		}
		s.serveTunnelStream(c, hello, deadline)
		return
	}
	if !s.admit(c.remoteAddr) {
		s.logf("conn ip=%s: extra stream refused", c.remoteAddr)
		c.close()
		return
	}
	if !s.registerConn(c) {
		c.close()
		return
	}
	defer s.finishConn(c)
	if ok {
		s.serveHello(c, hello, deadline)
	}
}

func cancelQUICStream(stream *quic.Stream) {
	stream.CancelRead(streamCancelCode)
	stream.CancelWrite(streamCancelCode)
}

func (s *Server) QUICConnections() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.quicConns)
}

func (s *Server) trackQUICConn(qconn *quic.Conn) {
	s.mu.Lock()
	if s.quicConns == nil {
		s.quicConns = make(map[*quic.Conn]struct{})
	}
	s.quicConns[qconn] = struct{}{}
	s.mu.Unlock()
}

func (s *Server) untrackQUICConn(qconn *quic.Conn) {
	s.mu.Lock()
	delete(s.quicConns, qconn)
	s.mu.Unlock()
}

func (s *Server) admit(remoteAddr string) bool {
	s.mu.Lock()
	closed := s.closed
	count := len(s.conns)
	s.mu.Unlock()
	if closed {
		s.logf("admit rejected: server closed ip=%s", remoteAddr)
		return false
	}
	if count >= maxConnections {
		s.logf("admit rejected: connection cap ip=%s conns=%d max=%d", remoteAddr, count, maxConnections)
		return false
	}
	if !s.allowHandshake(remoteAddr, time.Now()) {
		return false
	}
	s.logf("admitted ip=%s conns=%d", remoteAddr, count)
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

type nonceRecord struct {
	nonce string
	at    time.Time
}

func (s *Server) acceptNonce(deviceID, nonce string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.Add(-nonceReplayTTL)
	records := s.nonces[deviceID]
	kept := records[:0]
	for _, rec := range records {
		if rec.at.After(cutoff) {
			kept = append(kept, rec)
		}
	}
	for _, rec := range kept {
		if rec.nonce == nonce {
			s.nonces[deviceID] = kept
			return false
		}
	}
	kept = append(kept, nonceRecord{nonce: nonce, at: now})
	if len(kept) > nonceReplayLimit {
		kept = kept[len(kept)-nonceReplayLimit:]
	}
	s.nonces[deviceID] = kept
	return true
}

func (s *Server) device(id string) (Device, bool, string) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.ID != id {
			continue
		}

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
	for i := range s.devices {
		if s.devices[i].ID == id {
			s.devices[i].LastSeen = time.Now().UnixMilli()
			break
		}
	}
	s.mu.Unlock()
	if s.cfg.OnDeviceSeen != nil {
		s.cfg.OnDeviceSeen()
	}
	if s.cfg.OnPublishInterest != nil {
		s.cfg.OnPublishInterest()
	}
}

func (s *Server) removeConn(c *conn) {
	s.mu.Lock()
	_, wasRegistered := s.conns[c]
	delete(s.conns, c)
	if wasRegistered && len(s.conns) == 0 {
		s.signalConnectionChange()
	}
	s.mu.Unlock()
	if wasRegistered && s.cfg.OnPublishInterest != nil {
		s.cfg.OnPublishInterest()
	}
}

type streamConn = core.StreamConn

type StreamConn = core.StreamConn

type conn struct {
	srv         *Server
	id          string
	stream      streamConn
	qconn       *quic.Conn
	remoteAddr  string
	closeFn     func()
	castWriteMu sync.Mutex

	castOnly        atomic.Bool
	castSourceQuery atomic.Bool
	// Recent datagram-cast frames retained for chunk retransmission
	// (RTX) requests; see screencast_datagram.go. castDatagramOffUntil
	// (unix nano) disables datagram sending while loss is high.
	castRTXMu            sync.Mutex
	castRTXFrames        []*castPendingFrame
	castDatagramOffUntil atomic.Int64
	// Datagram sending starts disabled and is enabled only after
	// consecutive clean receiver-stats windows; a lossy window
	// disables it again (see screencast.go cast_stats handling).
	castDatagramOn          atomic.Bool
	castDatagramCleanStreak int // input-loop goroutine only
	relayed                 bool

	local bool

	peerUID uint32
	codec   frameCoder

	deviceID   string
	deviceName string

	sendMu sync.Mutex

	queue         chan []byte
	done          chan struct{}
	closeOnce     sync.Once
	closeDisarmed atomic.Bool

	chatSendMu  sync.Mutex
	chatOpenSeq atomic.Uint64
	syncMu      sync.Mutex
	blobMu      sync.Mutex
	docWriteMu  sync.Mutex
	mu          sync.Mutex
	chatWatch   chatSubscription

	gitWatchMu     sync.Mutex
	gitWatchSeq    uint64
	gitWatchCancel context.CancelFunc
	gitWatchStop   func()
	settingsSig    string

	commandsSig      string
	btwSig           string
	agentStatusSig   string
	runID            string
	resync           bool
	lastTerminalAt   time.Time
	lastTerminalText string

	shellWatched  bool
	lastShellAt   time.Time
	lastShellSig  string
	lastShellText string

	termAttached map[string]*terminalAttachment

	blobTransfers map[string]*blobTransfer

	syncPending []queuedSyncMessage

	docDeviceID string
}

type blobTransfer struct {
	id       string
	chunks   map[uint64][]byte
	size     int64
	final    uint64
	hasFinal bool
}

const maxBlobTransfers = 4

const maxBlobChunksPerTransfer = MaxBlobBytes/MaxBlobPutChunkBytes + 16

const maxBlobChunksPerConn = maxBlobTransfers * maxBlobChunksPerTransfer

func (s *Server) ServeStream(stream streamConn, remoteAddr string, closeFn func()) {
	if stream == nil {
		return
	}
	if remoteAddr == "" {
		remoteAddr = "relay"
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		if closeFn != nil {
			closeFn()
		}
		return
	}
	c := s.newConn(stream, remoteAddr, closeFn, true)
	deadline := time.Now().Add(handshakeTimeout)
	hello, ok := s.readHello(c, deadline)
	if ok && hello.Tunnel != nil {
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "tunnel requires a direct connection"})
		c.close()
		return
	}
	if !s.admit(remoteAddr) {
		c.close()
		return
	}
	if !s.registerConn(c) {
		c.close()
		return
	}
	defer s.finishConn(c)
	if ok {
		s.serveHello(c, hello, deadline)
	}
}

func (s *Server) newConn(stream streamConn, remoteAddr string, closeFn func(), relayed bool) *conn {
	return &conn{
		srv:           s,
		id:            fmt.Sprintf("c%d", s.connSeq.Add(1)),
		stream:        stream,
		remoteAddr:    remoteAddr,
		closeFn:       closeFn,
		relayed:       relayed,
		queue:         make(chan []byte, sendQueueSize),
		done:          make(chan struct{}),
		resync:        true,
		blobTransfers: make(map[string]*blobTransfer),
		termAttached:  make(map[string]*terminalAttachment),
	}
}

func (s *Server) registerConn(c *conn) bool {
	s.logf("conn %s ip=%s: opened", c.id, c.remoteAddr)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.logf("conn %s ip=%s: rejected, server closed", c.id, c.remoteAddr)
		return false
	}
	s.conns[c] = struct{}{}
	count := len(s.conns)
	if count == 1 {
		s.signalConnectionChange()
	}
	s.mu.Unlock()
	s.logf("conn %s ip=%s: registered conns=%d", c.id, c.remoteAddr, count)
	return true
}

func (s *Server) finishConn(c *conn) {
	s.removeConn(c)
	c.close()
	if sessions, ok := TerminalSessions(s.backend); ok {
		s.releaseTerminalAttach(c, sessions)
	}
}

type tunnelConn struct {
	conn     *conn
	deviceID string
	target   net.Conn
}

func (t *tunnelConn) close() {
	if t.target != nil {
		_ = t.target.Close()
	}
	if t.conn != nil {
		t.conn.close()
	}
}

func (s *Server) registerTunnel(t *tunnelConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.tunnels == nil {
		s.tunnels = make(map[*tunnelConn]struct{})
	}
	limit := s.tunnelStreamLimit
	if limit <= 0 {
		limit = maxTunnelStreams
	}
	if len(s.tunnels) >= limit {
		return false
	}
	s.tunnels[t] = struct{}{}
	return true
}

func (s *Server) unregisterTunnel(t *tunnelConn) {
	s.mu.Lock()
	delete(s.tunnels, t)
	s.mu.Unlock()
}

func (s *Server) tunnelHelloAuth(hello helloMessage) (Device, bool) {
	if hello.Tunnel == nil {
		return Device{}, false
	}
	device, ok, _ := s.device(hello.DeviceID)
	if !ok {
		return Device{}, false
	}
	nonce, err := base64.RawURLEncoding.DecodeString(hello.CNonce)
	if err != nil || len(nonce) != 32 {
		return Device{}, false
	}
	proof, err := base64.RawURLEncoding.DecodeString(hello.Proof)
	if err != nil || len(proof) != 32 {
		return Device{}, false
	}
	if !hmac.Equal(proof, TunnelProof(device.PSK, hello.V, hello.DeviceID, hello.CNonce, hello.Tunnel.Host, hello.Tunnel.Port)) {
		return Device{}, false
	}
	return device, true
}

func (s *Server) allowTunnelHandshake(deviceID string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := s.tunnelHandshakeLimit
	if limit <= 0 {
		limit = maxTunnelHandshakes
	}
	if s.tunnelTimes == nil {
		s.tunnelTimes = make(map[string][]time.Time)
	}
	cutoff := now.Add(-handshakeWindow)
	times := s.tunnelTimes[deviceID]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		s.tunnelTimes[deviceID] = kept
		return false
	}
	s.tunnelTimes[deviceID] = append(kept, now)
	return true
}

func (s *Server) serveTunnelStream(c *conn, hello helloMessage, deadline time.Time) {
	id, remoteAddr := c.id, c.remoteAddr
	stream := c.stream
	defer func() {
		_ = stream.Close()
		c.closeDisarmed.Store(true)
		c.close()
	}()
	device, ok := s.tunnelHelloAuth(hello)
	if !ok {
		s.logf("conn %s ip=%s: tunnel hello refused device=%q", id, remoteAddr, hello.DeviceID)
		return
	}
	if !s.acceptNonce(device.ID, hello.CNonce, time.Now()) {
		s.logf("conn %s ip=%s: replayed tunnel nonce device=%q", id, remoteAddr, hello.DeviceID)
		return
	}
	if !s.allowTunnelHandshake(device.ID, time.Now()) {
		s.logf("conn %s ip=%s: tunnel handshake budget spent device=%q", id, remoteAddr, hello.DeviceID)
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "too many tunnel handshakes"})
		return
	}

	target, ok := normalizeTunnelTarget(hello.Tunnel.Host)
	if !ok || !validTunnelPort(hello.Tunnel.Port) {
		s.logf("conn %s ip=%s: tunnel target refused host=%q port=%d", id, remoteAddr, hello.Tunnel.Host, hello.Tunnel.Port)
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "target must be a loopback address on port 1024-65535"})
		return
	}
	addr := net.JoinHostPort(target, strconv.Itoa(hello.Tunnel.Port))
	ctx, cancel := context.WithTimeout(context.Background(), tunnelDialTimeout)
	defer cancel()
	upstream, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		s.logf("conn %s ip=%s: tunnel dial %s: %v", id, remoteAddr, addr, err)
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: err.Error()})
		return
	}
	tunnel := &tunnelConn{conn: c, deviceID: device.ID, target: upstream}
	if !s.registerTunnel(tunnel) {
		_ = upstream.Close()
		_ = writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", Error: "too many open tunnels"})
		return
	}
	defer s.unregisterTunnel(tunnel)
	defer upstream.Close()

	if err := writeTunnelAck(stream, deadline, tunnelAck{T: "tunnel", OK: true}); err != nil {
		s.logf("conn %s ip=%s: tunnel ack: %v", id, remoteAddr, err)
		return
	}
	s.logf("conn %s ip=%s: tunnel open device=%q target=%s", id, remoteAddr, device.ID, addr)

	go func() {
		_, _ = io.Copy(upstream, stream)
		if cw, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	_, _ = io.Copy(stream, upstream)
}

func writeTunnelAck(stream streamConn, deadline time.Time, ack tunnelAck) error {
	raw, err := json.Marshal(ack)
	if err != nil {
		return err
	}
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(raw, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	return err
}

func (s *Server) readHello(c *conn, deadline time.Time) (helloMessage, bool) {
	stream := c.stream
	_ = stream.SetReadDeadline(deadline)
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		s.logf("conn %s ip=%s: read hello: %v", c.id, c.remoteAddr, err)
		return helloMessage{}, false
	}
	var hello helloMessage
	if err := json.Unmarshal(line, &hello); err != nil {
		s.logf("conn %s ip=%s: decode hello: %v", c.id, c.remoteAddr, err)
		return helloMessage{}, false
	}
	return hello, true
}

func (s *Server) serveHello(c *conn, hello helloMessage, deadline time.Time) {
	id, remoteAddr := c.id, c.remoteAddr
	stream := c.stream
	if hello.T != "hello" || hello.V != ProtocolVersion {
		s.logf("conn %s ip=%s: unsupported hello type=%q version=%d", id, remoteAddr, hello.T, hello.V)
		return
	}

	if hello.Local {
		s.logf("conn %s ip=%s: local hello on a paired transport", id, remoteAddr)
		return
	}
	if hello.Tunnel != nil {
		s.removeConn(c)
		s.serveTunnelStream(c, hello, deadline)
		return
	}

	if hello.HV != HandshakeVersion {
		s.logf("conn %s ip=%s: unsupported handshake version %d device=%q", id, remoteAddr, hello.HV, hello.DeviceID)
		refusal, err := json.Marshal(welcomeMessage{
			T: "welcome", V: ProtocolVersion, HV: HandshakeVersion,
			Error: "unsupported handshake version",
		})
		if err == nil {
			_ = stream.SetWriteDeadline(deadline)
			_, _ = stream.Write(append(refusal, '\n'))
			_ = stream.SetWriteDeadline(time.Time{})
		}
		return
	}
	device, ok, reason := s.device(hello.DeviceID)
	if !ok {
		s.logf("conn %s ip=%s: device %q rejected: %s", id, remoteAddr, hello.DeviceID, reason)
		return
	}
	nonce, err := base64.RawURLEncoding.DecodeString(hello.CNonce)
	if err != nil || len(nonce) != 32 {
		s.logf("conn %s ip=%s: bad nonce device=%q size=%d err=%v", id, remoteAddr, hello.DeviceID, len(nonce), err)
		return
	}
	proof, err := base64.RawURLEncoding.DecodeString(hello.Proof)
	if err != nil || len(proof) != 32 {
		s.logf("conn %s ip=%s: bad proof device=%q size=%d err=%v", id, remoteAddr, hello.DeviceID, len(proof), err)
		return
	}
	if !hmac.Equal(proof, HelloProof(device.PSK, HandshakeVersion, hello.DeviceID, hello.CNonce, hello.Eph)) {
		s.logf("conn %s ip=%s: proof mismatch device=%q", id, remoteAddr, hello.DeviceID)
		return
	}

	if !s.acceptNonce(device.ID, hello.CNonce, time.Now()) {
		s.logf("conn %s ip=%s: replayed hello nonce device=%q", id, remoteAddr, hello.DeviceID)
		return
	}
	clientPub, err := ParseEphemeralPublic(hello.Eph)
	if err != nil {
		s.logf("conn %s ip=%s: bad ephemeral key device=%q: %v", id, remoteAddr, hello.DeviceID, err)
		return
	}

	sNonce, err := randomToken(32)
	if err != nil {
		s.logf("conn %s ip=%s: server nonce: %v", id, remoteAddr, err)
		return
	}
	serverKey, err := NewEphemeralKey()
	if err != nil {
		s.logf("conn %s ip=%s: server ephemeral key: %v", id, remoteAddr, err)
		return
	}
	serverEph := EphemeralPublicText(serverKey)
	shared, err := SharedSecret(serverKey, clientPub)
	if err != nil {
		s.logf("conn %s ip=%s: shared secret device=%q: %v", id, remoteAddr, hello.DeviceID, err)
		return
	}
	welcome, err := json.Marshal(welcomeMessage{
		T:      "welcome",
		V:      ProtocolVersion,
		HV:     HandshakeVersion,
		SNonce: sNonce,
		Eph:    serverEph,

		Streams: !s.legacySingleStream,
		Proof:   base64.RawURLEncoding.EncodeToString(WelcomeProof(device.PSK, HandshakeVersion, hello.DeviceID, hello.CNonce, sNonce, hello.Eph, serverEph)),
	})
	if err != nil {
		s.logf("conn %s ip=%s: encode welcome: %v", id, remoteAddr, err)
		return
	}
	_ = stream.SetWriteDeadline(deadline)
	_, err = stream.Write(append(welcome, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		s.logf("conn %s ip=%s: write welcome: %v", id, remoteAddr, err)
		return
	}

	c2s, s2c := SessionKeys(device.PSK, HandshakeVersion, hello.DeviceID, hello.CNonce, sNonce, hello.Eph, serverEph, shared)
	deviceName := device.Name
	if hello.DeviceName != "" {
		deviceName = hello.DeviceName
	}
	c.castOnly.Store(hello.ScreenCast != nil)
	c.setCodec(c2s, s2c)
	if !s.authenticateConn(c, device, deviceName) {
		s.logf("conn %s ip=%s: device %q revoked during handshake", id, remoteAddr, device.ID)
		return
	}
	s.touchDevice(device.ID)
	if hello.ScreenCast != nil {
		c.serveScreenCast(*hello.ScreenCast)
		return
	}

	s.logf("conn %s ip=%s: authenticated device=%q name=%q conns=%d", id, remoteAddr, device.ID, deviceName, s.Connected())
	s.startServing(c, deviceName)
}

func (s *Server) startServing(c *conn, deviceName string) {
	go c.writeLoop()
	version := s.cfg.Version
	if version == "" {
		version = ServerVersion
	}
	relayURL, room := s.relayEndpoint()
	helloEv := helloEvent{
		ServerVersion: version, DeviceName: deviceName, SyncEpoch: s.syncEpoch,
		Relay: relayURL, Room: room,
	}
	if s.cfg.HostAPI >= 0 {
		helloEv.HostAPI = s.cfg.HostAPI
		if helloEv.HostAPI == 0 {
			helloEv.HostAPI = model.HostAPIVersion
		}
		if (model.Caps{Version: helloEv.HostAPI}).HasChatRestart() {
			_, canRestart := s.backend.(ChatRestartBackend)
			helloEv.ChatRestart = &canRestart
		}
	}
	chatBlobImages := true
	helloEv.ChatBlobImages = &chatBlobImages
	chatAttachments := true
	helloEv.ChatAttachments = &chatAttachments
	helloEv.ScreenCast = screenCastCapabilityFor(c)
	helloEv.Domains = s.cfg.Domains
	if helloEv.Domains == 0 {
		helloEv.Domains = model.DomainsAll
	}
	if s.cfg.Hosts != nil {
		helloEv.Hosts = s.cfg.Hosts()
	}
	if backend, ok := s.backend.(HostBackend); ok {
		if h := backend.Host(); h != nil {
			helloEv.Domains |= h.Caps().Domains & model.DomainSchedules
		}
	}
	c.pushEvent("hello", helloEv)
	if c.local && s.cfg.OnPublishInterest != nil {
		s.cfg.OnPublishInterest()
	}
	s.readFrames(c)
}

func (s *Server) readFrames(c *conn) {
	stream := c.stream
	for {
		frame, err := readWireFrame(stream)
		if err != nil {
			s.logf("conn %s ip=%s: read frame: %v", c.id, c.remoteAddr, err)
			return
		}
		plaintext, err := c.codec.Open(DirectionC2S, frame)
		if err != nil {
			s.logf("conn %s ip=%s: frame open: %v", c.id, c.remoteAddr, err)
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
		c.stopGitWatch()
		if c.closeFn != nil && !c.closeDisarmed.Load() {
			c.closeFn()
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

	c.close()
}

func (c *conn) pushEvent(name string, data any) {
	raw, err := json.Marshal(event{Event: name, Data: data})
	if err != nil {
		return
	}
	c.pushRaw(raw)
}

func (c *conn) pushRaw(raw []byte) {
	c.send(raw)
}

func (c *conn) setCodec(c2s, s2c []byte) {
	c.sendMu.Lock()
	c.codec = NewFrameCodec(c2s, s2c)
	c.sendMu.Unlock()
}

func (c *conn) setPlainCodec() {
	c.sendMu.Lock()
	c.codec = plainFrameCodec{}
	c.sendMu.Unlock()
}

func (c *conn) ready() bool {
	if c.castOnly.Load() {
		return false
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.codec != nil
}

func (c *conn) send(raw []byte) {
	if c.castOnly.Load() {
		return
	}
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
	c.chatWatch = chatSubscription{id: chatID, version: version, generation: c.chatWatch.generation + 1}
	c.settingsSig, c.commandsSig, c.btwSig, c.agentStatusSig = "", "", "", ""
	c.mu.Unlock()
	if c.srv != nil && c.srv.cfg.OnPublishInterest != nil {
		c.srv.cfg.OnPublishInterest()
	}
}

func (c *conn) chatState() chatSubscription {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.chatWatch
}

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

func (c *conn) pushChatCommands(chatID string, commands ChatCommandsResult, force bool) {
	result := nonNilChatCommands(commands)
	raw, err := json.Marshal(result)
	if err != nil {
		return
	}
	sig := string(raw)
	c.mu.Lock()
	changed := force || c.commandsSig != sig
	if changed {
		c.commandsSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.commands", chatCommandsEvent{ChatID: chatID, ChatCommandsResult: result})
	}
}

func (c *conn) pushChatBtw(chatID string, btw ChatBtwState, force bool) {
	state := nonNilChatBtw(btw)
	state.ChatID = chatID
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	sig := string(raw)
	c.mu.Lock()

	if !state.Open && c.btwSig == "" && !force {
		c.mu.Unlock()
		return
	}
	changed := force || c.btwSig != sig
	if changed {
		c.btwSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.btw", state)
	}
}

func (c *conn) pushChatAgentStatus(chatID string, status ChatAgentStatus, force bool) {
	state := nonNilChatAgentStatus(status)
	state.ChatID = chatID
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	sig := string(raw)
	empty := ChatActivityEmpty(state)
	c.mu.Lock()
	if empty && c.agentStatusSig == "" && !force {
		c.mu.Unlock()
		return
	}
	changed := force || c.agentStatusSig != sig
	if changed {
		c.agentStatusSig = sig
	}
	c.mu.Unlock()
	if changed {
		c.pushEvent("chat.agent_status", state)
	}
}

func (s *Server) callUI(fn func()) bool {
	done := make(chan struct{})
	var timedOut atomic.Bool
	s.post(func() {
		defer close(done)
		if timedOut.Load() {
			return
		}
		fn()
	})
	timer := time.NewTimer(uiCallTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		timedOut.Store(true)
		return false
	}
}

func (s *Server) callUIAsync(fn func(), onDone func(ok bool)) {
	done := make(chan struct{})
	var timedOut atomic.Bool
	s.post(func() {
		defer close(done)
		if timedOut.Load() {
			return
		}
		fn()
	})
	go func() {
		timer := time.NewTimer(uiCallTimeout)
		defer timer.Stop()
		select {
		case <-done:
			onDone(true)
		case <-timer.C:
			timedOut.Store(true)
			onDone(false)
		}
	}()
}

func syncTrace(raw string) string {
	if len(raw) == 8 {
		if _, err := hex.DecodeString(raw); err == nil {
			return raw
		}
	}
	return "-"
}

func (c *conn) callSyncUIAsync(req request, messages int, fn func() error, onDone func(ok bool, err error)) {
	const slow = 250 * time.Millisecond
	trace := syncTrace(req.Trace)
	queued := time.Now()
	var started atomic.Bool
	var callErr error
	c.srv.callUIAsync(func() {
		start := time.Now()
		started.Store(true)
		callErr = fn()
		elapsed := time.Since(start)
		wait := start.Sub(queued)
		if wait+elapsed >= slow || callErr != nil {
			code := "ok"
			if callErr != nil {
				code = errorCode(callErr)
			}
			c.srv.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=completed code=%s ui_queue_ms=%d ui_exec_ms=%d",
				req.Method, trace, req.ID, c.id, messages, len(req.Params), code, wait.Milliseconds(), elapsed.Milliseconds())
		}
	}, func(ok bool) {
		if !ok {
			c.srv.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=timeout code=not_ready ui_started=%t ui_wait_ms=%d",
				req.Method, trace, req.ID, c.id, messages, len(req.Params), started.Load(), time.Since(queued).Milliseconds())
			onDone(false, nil)
			return
		}
		onDone(true, callErr)
	})
}

func (c *conn) callSyncUI(req request, messages int, fn func() error) (bool, error) {
	const slow = 250 * time.Millisecond
	trace := syncTrace(req.Trace)
	queued := time.Now()
	var started atomic.Bool
	var callErr error
	ok := c.srv.callUI(func() {
		start := time.Now()
		started.Store(true)
		callErr = fn()
		elapsed := time.Since(start)
		wait := start.Sub(queued)
		if wait+elapsed >= slow || callErr != nil {
			code := "ok"
			if callErr != nil {
				code = errorCode(callErr)
			}
			c.srv.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=completed code=%s ui_queue_ms=%d ui_exec_ms=%d",
				req.Method, trace, req.ID, c.id, messages, len(req.Params), code, wait.Milliseconds(), elapsed.Milliseconds())
		}
	})
	if !ok {
		c.srv.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=timeout code=not_ready ui_started=%t ui_wait_ms=%d",
			req.Method, trace, req.ID, c.id, messages, len(req.Params), started.Load(), time.Since(queued).Milliseconds())
		return false, nil
	}
	return true, callErr
}

func (c *conn) respondUIResult(id int64, ok bool, result any, callErr error) {
	c.respondUIResultBusy(id, ok, "desktop is busy", result, callErr)
}

func (c *conn) respondUIResultBusy(id int64, ok bool, busyMsg string, result any, callErr error) {
	if !ok {
		c.respondError(id, "not_ready", busyMsg)
		return
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	c.respond(id, result)
}

func (c *conn) runUI(id int64, fn func() error) {
	var callErr error
	c.srv.callUIAsync(func() { callErr = fn() }, func(ok bool) {
		c.respondUIResult(id, ok, map[string]any{}, callErr)
	})
}

func runUIResult[T any](c *conn, id int64, fn func() (T, error)) {
	var result T
	var callErr error
	c.srv.callUIAsync(func() { result, callErr = fn() }, func(ok bool) {
		c.respondUIResult(id, ok, result, callErr)
	})
}

func (c *conn) runSyncUI(req request, messages int, fn func() error) {
	c.callSyncUIAsync(req, messages, fn, func(ok bool, err error) {
		c.respondUIResult(req.ID, ok, map[string]any{}, err)
	})
}

func (c *conn) handleRequest(req request) {
	s := c.srv
	if s.backend == nil {
		c.respondError(req.ID, "not_ready", "desktop is not ready")
		return
	}

	if c.handleHostMethod(req, s.backend) {
		return
	}
	if c.handleSSHResourceMethod(req, s.backend) {
		return
	}
	if c.handleChatRPC(req) || c.handleTerminalRPC(req) || c.handleBlobRPC(req) || c.handleBotRPC(req) || c.handleBoardRPC(req) {
		return
	}
	switch req.Method {
	case LocalMobileMethod:
		c.handleLocalMobile(req)
	case EngineEnvMethod:
		c.handleEngineEnv(req)

	case "git.watch":
		c.serveGitWatch(req)
	case "git.unwatch":
		c.stopGitWatch()
		c.respond(req.ID, map[string]any{})

	case "screen_cast.windows":
		c.respondScreenCastWindows(req.ID)
	case "screen_cast.apps":
		c.respondScreenCastApps(req.ID)

	case "docs.get", "chat.doc_meta", "chat.doc_list", "project.doc_list", "asset.doc_list",
		"chat.doc_items_page", "chat.doc_search", "chat.doc_turns", "chat.doc_changes", "chat.doc_snapshot":
		go s.handleChatDocChannel(c, req)

	case "chat.doc_append", "chat.doc_set_text", "chat.doc_set_fields", "chat.doc_retry",
		"chat.doc_create_row", "chat.doc_update_chat", "chat.doc_upsert_project",
		"chat.doc_delete_project", "chat.doc_rebind_chat",
		"chat.doc_rebind_project", "chat.doc_host_binding", "project.doc_host_binding",
		"project.doc_deleted", "host.doc_name", "chat.doc_title",
		"asset.doc_upsert", "asset.doc_delete":
		go func() {
			c.docWriteMu.Lock()
			defer c.docWriteMu.Unlock()
			s.handleChatDocChannel(c, req)
		}()

	case "sync":
		c.handleSyncRPC(req)

	case "preview.open":
		c.handlePreviewOpenRPC(req)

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
