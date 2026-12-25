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
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/quic-go/quic-go"

	"jijm/internal/core"
	"jijm/internal/localsync"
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

const maxRunKeys = 8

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

func validShellSize(cols, rows int) bool {
	if cols == 0 && rows == 0 {
		return true
	}
	return cols > 0 && cols <= MaxShellCols && rows > 0 && rows <= MaxShellRows
}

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

func captureChat(backend PublishSource, chatID string) (ChatSnapshot, func([]ChatItem), error) {
	if capturer, ok := backend.(chatCaptureBackend); ok {
		return capturer.CaptureChat(chatID)
	}
	chat, err := backend.Chat(chatID)
	return chat, nil, err
}

type ShellBackend = core.ShellBackend

type RunTerminalBackend = core.RunTerminalBackend

var (
	effortValues         = []string{"", "low", "medium", "high", "xhigh", "max"}
	permissionModeValues = []string{"dontAsk", "default", "acceptEdits", "plan", "auto", "bypassPermissions"}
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

func validEngineValue(value string) bool {
	switch value {
	case "claude", "agy", "codex", "pi":
		return true
	default:
		return false
	}
}

func validChatItemID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == ':', r == '.':
		default:
			return false
		}
	}
	return true
}

func validClientChatID(id string) bool { return core.IsHexID(id, 8) }

const (
	clientMsgSeenTTL   = 24 * time.Hour
	clientMsgSeenLimit = 2048
)

func (s *Server) isClientMsgSeen(chatID, msgID string) bool {
	if msgID == "" {
		return false
	}
	key := chatID + "\x00" + msgID
	s.mu.Lock()
	defer s.mu.Unlock()
	ts, ok := s.sentClientMsgs[key]
	if !ok {
		return false
	}
	if time.Since(ts) > clientMsgSeenTTL {
		delete(s.sentClientMsgs, key)
		return false
	}
	return true
}

func (s *Server) markClientMsgSeen(chatID, msgID string) {
	if msgID == "" {
		return
	}
	now := time.Now()
	key := chatID + "\x00" + msgID
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sentClientMsgs == nil {
		s.sentClientMsgs = make(map[string]time.Time)
	}
	if len(s.sentClientMsgs) >= clientMsgSeenLimit {
		cutoff := now.Add(-clientMsgSeenTTL)
		for k, ts := range s.sentClientMsgs {
			if ts.Before(cutoff) {
				delete(s.sentClientMsgs, k)
			}
		}
		if len(s.sentClientMsgs) >= clientMsgSeenLimit {
			clear(s.sentClientMsgs)
		}
	}
	s.sentClientMsgs[key] = now
}

func chatSendError(text string, images []ChatImageUpload, attachments []ChatAttachmentUpload) string {
	if len(images) > MaxChatImages {
		return fmt.Sprintf("at most %d images per message", MaxChatImages)
	}
	if len(attachments) > MaxChatAttachments {
		return fmt.Sprintf("at most %d attachments per message", MaxChatAttachments)
	}
	if strings.TrimSpace(text) == "" && len(images) == 0 && len(attachments) == 0 {
		return "text, images or attachments required"
	}
	for i, attachment := range attachments {
		if !ValidBlobID(attachment.BlobID) {
			return fmt.Sprintf("attachment %d has invalid blob id", i+1)
		}
		if strings.TrimSpace(attachment.Name) == "" {
			return fmt.Sprintf("attachment %d has no name", i+1)
		}
	}
	total := 0
	for i, img := range images {
		switch img.MediaType {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return fmt.Sprintf("image %d has unsupported media type", i+1)
		}
		if img.BlobID != "" {
			if !ValidBlobID(img.BlobID) {
				return fmt.Sprintf("image %d has invalid blob id", i+1)
			}
			if len(img.Data) > 0 {
				return fmt.Sprintf("image %d has both blob_id and data", i+1)
			}
			continue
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

const maxGitTextBytes = 300 << 10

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

func gitDiffResultFits(result GitFileDiffResult) bool {
	raw, err := json.Marshal(result)
	return err == nil && len(raw) <= maxFilesResultBytes
}

func clampGitDiffResult(result GitFileDiffResult) GitFileDiffResult {
	result.Staged = clampGitText(result.Staged)
	result.Work = clampGitText(result.Work)
	for i := range result.UntrackedEntries {
		result.UntrackedEntries[i].Diff = clampGitText(result.UntrackedEntries[i].Diff)
	}
	if gitDiffResultFits(result) {
		return result
	}
	result.Truncated = true
	entries := result.UntrackedEntries
	result.UntrackedEntries = []GitUntrackedEntry{}
	best := 0
	lo, hi := 0, len(entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := result
		candidate.UntrackedEntries = entries[:mid]
		if gitDiffResultFits(candidate) {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	result.UntrackedEntries = append([]GitUntrackedEntry{}, entries[:best]...)

	for !gitDiffResultFits(result) {
		switch {
		case len(result.Work.Text) > 0 && len(result.Work.Text) >= len(result.Staged.Text):
			result.Work.Text = cutGitTextAt(result.Work.Text, len(result.Work.Text)/2)
			result.Work.Truncated = true
		case len(result.Staged.Text) > 0:
			result.Staged.Text = cutGitTextAt(result.Staged.Text, len(result.Staged.Text)/2)
			result.Staged.Truncated = true
		default:
			result.UntrackedEntries = []GitUntrackedEntry{}
			return result
		}
	}
	return result
}

func cutGitTextAt(text string, size int) string {
	if size >= len(text) {
		return text
	}
	if size < 0 {
		size = 0
	}
	for size > 0 && !utf8.RuneStart(text[size]) {
		size--
	}
	return text[:size]
}

func clampGitCommitResult(result GitCommitResult) GitCommitResult {
	result.Patch = clampGitText(result.Patch)
	return result
}

func gitCommitHashOK(hash string) bool {
	if len(hash) < 4 || len(hash) > 64 {
		return false
	}
	for _, r := range hash {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			continue
		}
		return false
	}
	return true
}

const maxFilesResultBytes = MaxFrameSize - aeadTagSize - 1024

func clampGitRepos(result GitReposResult) GitReposResult {
	if result.Paths == nil {
		result.Paths = []string{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := GitReposResult{
		ProjectID: result.ProjectID, Root: result.Root,
		Paths: []string{}, Limited: true, Error: result.Error,
	}
	lo, hi := 0, len(result.Paths)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := GitReposResult{
			ProjectID: result.ProjectID, Root: result.Root,
			Paths: result.Paths[:mid], Limited: true, Error: result.Error,
		}
		if candidate.Paths == nil {
			candidate.Paths = []string{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func clampFilesList(result FilesListResult) FilesListResult {
	if result.Entries == nil {
		result.Entries = []FileEntry{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := FilesListResult{Path: result.Path, Entries: []FileEntry{}}
	lo, hi := 0, len(result.Entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := FilesListResult{Path: result.Path, Entries: result.Entries[:mid]}
		if candidate.Entries == nil {
			candidate.Entries = []FileEntry{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func clampDirList(result DirListResult) DirListResult {
	if result.Entries == nil {
		result.Entries = []DirEntry{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := DirListResult{Path: result.Path, Entries: []DirEntry{}}
	lo, hi := 0, len(result.Entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := DirListResult{Path: result.Path, Entries: result.Entries[:mid]}
		if candidate.Entries == nil {
			candidate.Entries = []DirEntry{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func clampFilesRead(result FilesReadResult) FilesReadResult {
	for {
		raw, err := json.Marshal(result)
		if err == nil && len(raw) <= maxFilesResultBytes {
			return result
		}
		if len(result.ImageData) > 0 {
			result.ImageData = nil
			result.ImageMediaType = ""
			result.Binary = true
			continue
		}
		if err != nil || result.Text == "" {
			return result
		}
		cut := len(result.Text) * 3 / 4
		for cut > 0 && !utf8.RuneStart(result.Text[cut]) {
			cut--
		}
		result.Text = result.Text[:cut]
		result.Truncated = true
	}
}

func clampChatFileResult(result ChatFileResult) ChatFileResult {
	if len(result.ImageData) > MaxChatImageBytes {
		result.ImageData = nil
		result.ImageMediaType = ""
		result.ImageWidth = 0
		result.ImageHeight = 0
		result.Binary = true
	}
	for {
		raw, err := json.Marshal(result)
		if err == nil && len(raw) <= maxFilesResultBytes {
			return result
		}
		if len(result.ImageData) > 0 {
			result.ImageData = nil
			result.ImageMediaType = ""
			result.ImageWidth = 0
			result.ImageHeight = 0
			result.Binary = true
			continue
		}
		if len(result.Entries) > 0 {
			result.Entries = result.Entries[:len(result.Entries)/2]
			result.Truncated = true
			continue
		}
		if len(result.Candidates) > 0 {
			result.Candidates = result.Candidates[:len(result.Candidates)/2]
			result.Truncated = true
			continue
		}
		if err != nil || result.Text == "" {
			return result
		}
		cut := len(result.Text) * 3 / 4
		for cut > 0 && !utf8.RuneStart(result.Text[cut]) {
			cut--
		}
		result.Text = result.Text[:cut]
		result.Truncated = true
	}
}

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
		if size > budget || total+size > budget {
			continue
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
	srv        *Server
	id         string
	stream     streamConn
	remoteAddr string
	closeFn    func()

	castOnly        atomic.Bool
	castSourceQuery atomic.Bool
	relayed         bool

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

func (s *Server) serveStream(c *conn, deadline time.Time) {
	hello, ok := s.readHello(c, deadline)
	if !ok {
		return
	}
	s.serveHello(c, hello, deadline)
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

var (
	chatCommandsPollEvery = 50 * time.Millisecond
	chatCommandsWait      = 6 * time.Second
)

func (c *conn) serveChatCommands(id int64, backend ChatCommandsBackend, chatID, projectID, engine string, refresh bool) {
	useProject := chatID == ""
	projBackend, hasProjectBackend := backend.(ProjectCommandsBackend)
	snapshot := func() (ChatCommandsResult, error, bool) {
		var result ChatCommandsResult
		var callErr error
		if useProject {
			if !hasProjectBackend {
				return ChatCommandsResult{}, ErrUnsupported, true
			}
			if !c.srv.callUI(func() { result, callErr = projBackend.ProjectCommandsSnapshot(projectID, engine) }) {
				return ChatCommandsResult{}, nil, false
			}
			return result, callErr, true
		}
		if !c.srv.callUI(func() { result, callErr = backend.ChatCommandsSnapshot(chatID) }) {
			return ChatCommandsResult{}, nil, false
		}
		return result, callErr, true
	}
	result, callErr, ok := snapshot()
	if !ok {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if !useProject && errors.Is(callErr, ErrUnknownChat) && hasProjectBackend && (projectID != "" || engine != "") {
		useProject = true
		result, callErr, ok = snapshot()
		if !ok {
			c.respondError(id, "not_ready", "desktop is busy")
			return
		}
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	if result.Loaded || (result.Error != "" && !refresh) {
		c.respond(id, nonNilChatCommands(result))
		return
	}
	if !c.srv.callUI(func() {
		if useProject {
			callErr = projBackend.RefreshProjectCommands(projectID, engine)
		} else {
			callErr = backend.RefreshChatCommands(chatID)
		}
	}) {
		c.respondError(id, "not_ready", "desktop is busy")
		return
	}
	if callErr != nil {
		c.respondError(id, errorCode(callErr), callErr.Error())
		return
	}
	deadline := time.Now().Add(chatCommandsWait)
	for time.Now().Before(deadline) {
		select {
		case <-c.done:
			return
		case <-time.After(chatCommandsPollEvery):
		}
		result, callErr, ok = snapshot()
		if !ok {
			c.respondError(id, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(id, errorCode(callErr), callErr.Error())
			return
		}
		if result.Loaded || result.Error != "" {
			c.respond(id, nonNilChatCommands(result))
			return
		}
	}
	result.Error = "命令加载超时"
	c.respond(id, nonNilChatCommands(result))
}

func (s *Server) pushChatOpen(c *conn, chatID string, chat ChatSnapshot, haveVersion uint64, epoch string) {
	deviceID := c.authenticatedDeviceID()
	prev, seen := s.chatSeen(deviceID, chatID)
	capable := epoch != "" || (seen && prev.delta)
	if haveVersion != 0 && epoch != "" && epoch == s.syncEpoch && seen && prev.version == haveVersion &&
		(!prev.ackSeen || prev.acked == haveVersion) {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
		ObservedRepo: chat.ObservedRepo, ObservedWorktree: chat.ObservedWorktree,
		ObservedRev: chat.ObservedRev,
	})
	s.rememberChat(deviceID, chatID, chat, capable)
}

func (s *Server) pushChatUpdate(c *conn, chatID string, chat ChatSnapshot) {
	deviceID := c.authenticatedDeviceID()
	if prev, ok := s.chatSeen(deviceID, chatID); ok && prev.delta {
		if s.pushChatDelta(c, chatID, prev, chat) {
			s.rememberChat(deviceID, chatID, chat, true)
			return
		}
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: chat.Version,
		Items: nonNilItems(chat.Items), Truncated: chat.Truncated,
		ObservedRepo: chat.ObservedRepo, ObservedWorktree: chat.ObservedWorktree,
		ObservedRev: chat.ObservedRev,
	})

	s.rememberChat(deviceID, chatID, chat, false)
}

func (s *Server) pushChatDelta(c *conn, chatID string, prev deviceChatSeen, chat ChatSnapshot) bool {
	delta := buildChatDelta(chatID, prev, chat)
	raw, err := json.Marshal(delta)
	if err != nil || len(raw) > maxEventBodyBytes {
		return false
	}
	c.pushEvent("chat.delta", delta)
	return true
}

func buildChatDelta(chatID string, prev deviceChatSeen, chat ChatSnapshot) chatDeltaEvent {
	delta := chatDeltaEvent{
		ChatID:           chatID,
		BaseVersion:      prev.version,
		Version:          chat.Version,
		Upsert:           []ChatItem{},
		ObservedRepo:     chat.ObservedRepo,
		ObservedWorktree: chat.ObservedWorktree,
		ObservedRev:      chat.ObservedRev,
	}
	prevByID := make(map[string]ChatItem, len(prev.items))
	for _, item := range prev.items {
		prevByID[item.ID] = item
	}
	current := make(map[string]ChatItem, len(chat.Items))
	overlap := 0
	for _, item := range chat.Items {
		current[item.ID] = item
		if _, ok := prevByID[item.ID]; ok {
			overlap++
		}
	}

	reset := len(chat.Items) > 0 && overlap*2 < len(chat.Items)
	if reset {
		delta.Reset = true
		delta.Upsert = nonNilItems(chat.Items)
	} else {
		for _, item := range chat.Items {
			if old, ok := prevByID[item.ID]; !ok || !chatItemsEqual(old, item) {
				delta.Upsert = append(delta.Upsert, item)
			}
		}
	}
	if !chat.Truncated || reset {
		for id := range prevByID {
			if _, ok := current[id]; !ok {
				delta.Remove = append(delta.Remove, id)
			}
		}
	} else {

		for id := range prevByID {
			if _, ok := current[id]; !ok && core.IsStreamReplyID(id) {
				delta.Remove = append(delta.Remove, id)
			}
		}
	}
	sort.Strings(delta.Remove)
	return delta
}

func chatItemsEqual(a, b ChatItem) bool {
	if a.ID != b.ID || a.ReplyTo != b.ReplyTo || a.Kind != b.Kind || a.Text != b.Text || a.RunID != b.RunID ||
		a.ToolName != b.ToolName || a.ToolDetail != b.ToolDetail || a.ToolSummary != b.ToolSummary ||
		a.ToolDone != b.ToolDone || a.ToolOK != b.ToolOK || a.ToolUnknown != b.ToolUnknown ||
		a.PermissionID != b.PermissionID || a.PermissionState != b.PermissionState ||
		a.PermissionNote != b.PermissionNote || a.PermissionError != b.PermissionError ||
		a.HasImages != b.HasImages || a.HasAttachments != b.HasAttachments ||

		a.ExecState != b.ExecState || a.ExecAttempt != b.ExecAttempt ||
		a.ExecError != b.ExecError {
		return false
	}
	if !chatQuestionsEqual(a.Questions, b.Questions) || !chatAnswersEqual(a.QuestionAnswers, b.QuestionAnswers) {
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
	if len(a.Attachments) != len(b.Attachments) {
		return false
	}
	for i := range a.Attachments {
		if a.Attachments[i] != b.Attachments[i] {
			return false
		}
	}
	return true
}

func chatQuestionsEqual(a, b []ChatQuestion) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Header != b[i].Header || a[i].Question != b[i].Question ||
			a[i].MultiSelect != b[i].MultiSelect || len(a[i].Options) != len(b[i].Options) {
			return false
		}
		for j := range a[i].Options {
			if a[i].Options[j] != b[i].Options[j] {
				return false
			}
		}
	}
	return true
}

func chatAnswersEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for question, answer := range a {
		if other, ok := b[question]; !ok || other != answer {
			return false
		}
	}
	return true
}

func (s *Server) chatSeen(deviceID, chatID string) (deviceChatSeen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen, ok := s.seen[seenKey{deviceID: deviceID, chatID: chatID}]
	if !ok {
		return deviceChatSeen{}, false
	}
	return seen, true
}

func (s *Server) rememberChat(deviceID, chatID string, chat ChatSnapshot, delta bool) {
	items := append([]ChatItem(nil), chat.Items...)
	key := seenKey{deviceID: deviceID, chatID: chatID}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, exists := s.seen[key]
	if exists && old.version > chat.Version {

		return
	}
	if !exists {
		if s.deviceChatCountLocked(deviceID) >= maxChatSeenChats {
			s.evictOldestChatLocked(deviceID)
		}
		if s.deviceChatCountLocked(deviceID) == 0 &&
			s.deviceCountLocked() >= maxChatSeenDevices {
			s.evictOldestDeviceLocked()
		}
	}
	delta = delta || old.delta
	s.seenSeq++
	s.seen[key] = deviceChatSeen{
		version:          chat.Version,
		acked:            old.acked,
		ackSeen:          old.ackSeen,
		items:            items,
		truncated:        chat.Truncated,
		delta:            delta,
		touched:          s.seenSeq,
		observedRepo:     chat.ObservedRepo,
		observedWorktree: chat.ObservedWorktree,
		observedRev:      chat.ObservedRev,
	}
}

func (s *Server) ackChat(c *conn, chatID string, version uint64) {
	deviceID := c.authenticatedDeviceID()
	key := seenKey{deviceID: deviceID, chatID: chatID}
	s.mu.Lock()
	prev, ok := s.seen[key]
	if !ok {
		s.mu.Unlock()
		return
	}
	if version > prev.version {

		version = prev.version
	}
	if version > prev.acked || !prev.ackSeen {
		prev.acked = version
	}
	prev.ackSeen = true

	prev.delta = true
	s.seenSeq++
	prev.touched = s.seenSeq
	s.seen[key] = prev
	s.mu.Unlock()

	if version >= prev.version {
		return
	}

	c.chatSendMu.Lock()
	defer c.chatSendMu.Unlock()
	if c.chatState().id != chatID {
		return
	}
	latest, ok := s.chatSeen(deviceID, chatID)
	if !ok || version >= latest.version {
		return
	}
	c.pushEvent("chat", chatEvent{
		ChatID: chatID, Version: latest.version,
		Items: nonNilItems(latest.items), Truncated: latest.truncated,
	})
}

func (s *Server) deviceChatCountLocked(deviceID string) int {
	count := 0
	for key := range s.seen {
		if key.deviceID == deviceID {
			count++
		}
	}
	return count
}

func (s *Server) deviceCountLocked() int {
	devices := make(map[string]struct{}, len(s.seen))
	for key := range s.seen {
		devices[key.deviceID] = struct{}{}
	}
	return len(devices)
}

func (s *Server) evictOldestChatLocked(deviceID string) {
	var oldest seenKey
	var oldestTouched uint64
	found := false
	for key, seenByChat := range s.seen {
		if key.deviceID != deviceID {
			continue
		}
		if !found || seenByChat.touched < oldestTouched {
			oldest = key
			oldestTouched = seenByChat.touched
			found = true
		}
	}
	if found {
		delete(s.seen, oldest)
	}
}

func (s *Server) evictOldestDeviceLocked() {
	var oldestDevice string
	var oldestTouched uint64
	found := false
	for key, seenByChat := range s.seen {
		if !found || seenByChat.touched < oldestTouched {
			oldestDevice = key.deviceID
			oldestTouched = seenByChat.touched
			found = true
		}
	}
	if !found {
		return
	}
	for key := range s.seen {
		if key.deviceID == oldestDevice {
			delete(s.seen, key)
		}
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

func shellStatusSig(status ShellStatusResult) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%t",
		status.State, status.Status, status.Host, status.Cwd, status.Running)
}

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

func (c *conn) respondTerminalAttach(id int64, runID string, result ShellAttachResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.termAttached == nil {
		c.termAttached = make(map[string]*terminalAttachment)
	}
	c.respond(id, result)
	c.termAttached[runID] = &terminalAttachment{runID: runID}
}

func (c *conn) clearTerminalAttach(runID string) {
	c.mu.Lock()
	delete(c.termAttached, runID)
	c.mu.Unlock()
}

func (c *conn) terminalAttachment(runID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.termAttached[runID]
	return ok
}

func (c *conn) dueTerminalAttachments(now time.Time) []*terminalAttachment {
	c.mu.Lock()
	defer c.mu.Unlock()
	due := make([]*terminalAttachment, 0, len(c.termAttached))
	for _, attachment := range c.termAttached {
		if now.Sub(attachment.lastFrameAt) >= shellFrameInterval {
			attachment.lastFrameAt = now
			due = append(due, attachment)
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].runID < due[j].runID })
	return due
}

func (c *conn) takeTerminalAttachments() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := make([]string, 0, len(c.termAttached))
	for runID := range c.termAttached {
		keys = append(keys, runID)
	}
	c.termAttached = make(map[string]*terminalAttachment)
	sort.Strings(keys)
	return keys
}

func (s *Server) releaseTerminalAttach(c *conn, sessions TerminalSessionBackend) {
	keys := c.takeTerminalAttachments()
	if sessions == nil {
		return
	}
	for _, runID := range keys {
		runID := runID
		if !sessions.Serves(runID) {
			continue
		}
		s.post(func() { sessions.Detach(c.id, runID) })
	}
}

func (c *conn) pushTerminalFrame(runID string, frame ShellFrame) {
	event := terminalFrameEvent(runID)
	closed := frame.Closed
	frame.Closed = false
	first := true
	for len(frame.Data) > 0 {
		n := min(len(frame.Data), MaxShellFrameBytes)
		part := ShellFrame{Data: frame.Data[:n], AtMS: frame.AtMS, RunID: runID}
		if first {
			part.Cols, part.Rows = frame.Cols, frame.Rows
			first = false
		}
		frame.Data = frame.Data[n:]
		if len(frame.Data) == 0 && closed {
			part.Closed = true
			part.ExitCode = frame.ExitCode
			part.Error = frame.Error
		}
		c.pushEvent(event, part)
	}
	if !closed {
		return
	}
	if !first {
		return
	}

	c.pushEvent(event, ShellFrame{
		RunID: runID, Closed: true, ExitCode: frame.ExitCode,
		Error: frame.Error, AtMS: frame.AtMS,
	})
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

func (c *conn) blobChunkCount() int {
	total := 0
	for _, t := range c.blobTransfers {
		total += len(t.chunks)
	}
	return total
}

func (c *conn) addBlobChunk(id, transferID string, seq uint64, final bool, data []byte) ([]byte, error) {
	t := c.blobTransfers[transferID]
	if t == nil {
		if len(c.blobTransfers) >= maxBlobTransfers {
			return nil, errors.New("too many concurrent blob transfers")
		}
		t = &blobTransfer{id: id, chunks: make(map[uint64][]byte)}
		c.blobTransfers[transferID] = t
	}
	if t.id != id {
		return nil, errors.New("transfer_id belongs to another blob")
	}
	if t.hasFinal && seq > t.final {
		return nil, errors.New("chunk after the final chunk")
	}
	if existing, ok := t.chunks[seq]; ok {
		if !bytes.Equal(existing, data) {
			return nil, errors.New("duplicate chunk carries different bytes")
		}
	} else {

		if len(t.chunks) >= maxBlobChunksPerTransfer {
			delete(c.blobTransfers, transferID)
			return nil, fmt.Errorf("transfer exceeds %d chunks", maxBlobChunksPerTransfer)
		}
		if c.blobChunkCount() >= maxBlobChunksPerConn {
			delete(c.blobTransfers, transferID)
			return nil, errors.New("connection has too many pending blob chunks")
		}
		if t.size+int64(len(data)) > MaxBlobBytes {
			delete(c.blobTransfers, transferID)
			return nil, fmt.Errorf("blob exceeds %d MiB", MaxBlobBytes>>20)
		}
		t.chunks[seq] = append([]byte(nil), data...)
		t.size += int64(len(data))
	}
	if !final {
		return nil, nil
	}
	if t.hasFinal && seq != t.final {
		delete(c.blobTransfers, transferID)
		return nil, errors.New("conflicting final chunk")
	}
	for got := range t.chunks {
		if got > seq {

			delete(c.blobTransfers, transferID)
			return nil, errors.New("final chunk is not the last sequence")
		}
	}
	t.hasFinal, t.final = true, seq
	if uint64(len(t.chunks)) != seq+1 {

		return nil, errors.New("final chunk arrived before its earlier chunks")
	}
	out := make([]byte, 0, t.size)
	for i := uint64(0); i <= seq; i++ {
		chunk, ok := t.chunks[i]
		if !ok {
			return nil, errors.New("final chunk arrived before its earlier chunks")
		}
		out = append(out, chunk...)
	}
	delete(c.blobTransfers, transferID)
	return out, nil
}

type queuedSyncMessage struct {
	msg  localsync.Message
	size int
}

func encodeSyncMessages(messages []localsync.Message) ([]queuedSyncMessage, error) {
	encoded := make([]queuedSyncMessage, 0, len(messages))
	for _, msg := range messages {
		raw, err := json.Marshal(msg)
		if err != nil {
			return nil, fmt.Errorf("encode %s message: %w", msg.Type, err)
		}
		encoded = append(encoded, queuedSyncMessage{msg: msg, size: len(raw)})
	}
	return encoded, nil
}

func takeSyncPage(q []queuedSyncMessage, budget int) ([]localsync.Message, []queuedSyncMessage) {
	page := make([]localsync.Message, 0, len(q))
	total := 0
	n := 0
	for n < len(q) {
		size := q[n].size
		if len(page) > 0 && total+size > budget {
			break
		}
		page = append(page, q[n].msg)
		total += size
		n++
	}
	return page, q[n:]
}

func wrapSyncResult(page []localsync.Message, more bool, acceptZstd bool) SyncResult {
	if acceptZstd {
		if compressed, ok, err := EncodeSyncMessagesZstd(page); err == nil && ok {
			return SyncResult{
				Messages:     []localsync.Message{},
				MessagesZstd: compressed,
				More:         more,
			}
		}
	}
	return SyncResult{Messages: page, More: more}
}

func (c *conn) queueSyncReply(messages []localsync.Message, acceptZstd bool) (SyncResult, error) {
	if acceptZstd && len(messages) > 0 {
		if compressed, ok, err := EncodeSyncMessagesZstd(messages); err == nil && ok {
			c.mu.Lock()
			c.syncPending = nil
			c.mu.Unlock()
			return SyncResult{
				Messages:     []localsync.Message{},
				MessagesZstd: compressed,
				More:         false,
			}, nil
		}
	}
	encoded, err := encodeSyncMessages(messages)
	if err != nil {
		return SyncResult{}, err
	}
	page, rest := takeSyncPage(encoded, syncReplyPageBytes)
	queued := 0
	for _, item := range rest {
		queued += item.size
	}
	if queued > syncReplyQueueBytes {
		return SyncResult{}, fmt.Errorf("%w: reply leaves %d KiB queued, limit %d KiB",
			ErrSyncBacklog, queued>>10, syncReplyQueueBytes>>10)
	}
	c.mu.Lock()
	c.syncPending = rest
	c.mu.Unlock()
	return wrapSyncResult(page, len(rest) > 0, acceptZstd), nil
}

func (c *conn) drainSyncPage(acceptZstd bool) SyncResult {
	c.mu.Lock()
	page, rest := takeSyncPage(c.syncPending, syncReplyPageBytes)
	c.syncPending = rest
	c.mu.Unlock()
	return wrapSyncResult(page, len(rest) > 0, acceptZstd)
}

func (c *conn) syncReplyPending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.syncPending) > 0
}

type docsChangedEvent struct {
	DocID string `json:"doc_id"`
}

func (s *Server) BroadcastDocsChanged(docID string) {
	if s == nil {
		return
	}
	docID = strings.TrimSpace(docID)
	if docID != "workspace" && !strings.HasPrefix(docID, "chat-") {
		return
	}
	s.mu.Lock()
	conns := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	event := docsChangedEvent{DocID: docID}
	for _, c := range conns {
		if c.authenticatedDeviceID() == "" {
			continue
		}
		c.pushEvent("docs.changed", event)
	}
}

func validDocName(name string) bool {
	return name == core.ChatsDoc || name == core.ProjectsDoc
}

func validChatDocName(name string) bool {
	id, ok := strings.CutPrefix(name, "chat-")
	return ok && id != "" && id != "." && id != ".." &&
		!strings.ContainsAny(id, `/\`) && !strings.Contains(id, "..")
}

func (s *Server) handleChatDocChannel(c *conn, req request) {
	backend := func() (ChatDocBackend, bool) {
		b, ok := s.backend.(ChatDocBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", req.Method+" is not supported")
		}
		return b, ok
	}
	fail := func(err error) {
		c.respondError(req.ID, errorCode(err), err.Error())
	}
	badRequest := func(msg string) {
		c.respondError(req.ID, "bad_request", msg)
	}

	switch req.Method {
	case "docs.get":
		var params struct {
			Name string `json:"name"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !(validDocName(params.Name) || validChatDocName(params.Name)) {
			badRequest("unknown document name")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		value, version, err := b.DocGet(params.Name)
		if err != nil {
			fail(err)
			return
		}
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
		if len(value) > MaxFrameSize-1024 {
			c.respondError(req.ID, "too_large", fmt.Sprintf("docs.get %s: %d bytes exceeds the frame limit", params.Name, len(value)))
			return
		}
		c.respond(req.ID, struct {
			Value   json.RawMessage `json:"value"`
			Version uint64          `json:"version"`
		}{Value: value, Version: version})

	case "docs.set":
		var params struct {
			Name    string          `json:"name"`
			Value   json.RawMessage `json:"value"`
			Version *uint64         `json:"version"`
		}
		if err := decodeParams(req.Params, &params); err != nil || !validDocName(params.Name) ||
			len(params.Value) == 0 || string(params.Value) == "null" || params.Version == nil ||
			!json.Valid(params.Value) {
			badRequest("name, value and version required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		version, err := b.DocSetRaw(params.Name, params.Value, *params.Version)
		if err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, struct {
			Version uint64 `json:"version"`
		}{Version: version})

	case "chat.doc_append":
		var params struct {
			ChatID string          `json:"chat_id"`
			Item   json.RawMessage `json:"item"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			len(params.Item) == 0 || string(params.Item) == "null" {
			badRequest("chat_id and item required")
			return
		}
		var item core.ChatItem
		if err := json.Unmarshal(params.Item, &item); err != nil {
			badRequest("invalid item")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		docID, err := b.AppendChatDocItem(params.ChatID, item)
		if err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, struct {
			DocID string `json:"doc_id"`
		}{DocID: docID})

	case "chat.doc_set_text":
		var params struct {
			ChatID string  `json:"chat_id"`
			ItemID string  `json:"item_id"`
			Text   *string `json:"text"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			params.ItemID == "" || params.Text == nil {
			badRequest("chat_id, item_id and text required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.SetChatDocItemText(params.ChatID, params.ItemID, *params.Text); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_set_fields":
		var params struct {
			ChatID string         `json:"chat_id"`
			ItemID string         `json:"item_id"`
			Fields map[string]any `json:"fields"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			params.ItemID == "" || params.Fields == nil {
			badRequest("chat_id, item_id and fields required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.SetChatDocItemFields(params.ChatID, params.ItemID, params.Fields); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_retry":
		var params struct {
			ChatID string `json:"chat_id"`
			ItemID string `json:"item_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" || params.ItemID == "" {
			badRequest("chat_id and item_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		attempt, err := b.RetryChatDocItem(params.ChatID, params.ItemID)
		if err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, struct {
			Attempt int `json:"attempt"`
		}{Attempt: attempt})

	case "chat.doc_create_row":
		var params struct {
			Chat json.RawMessage `json:"chat"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			len(params.Chat) == 0 || string(params.Chat) == "null" {
			badRequest("chat required")
			return
		}
		var chat core.Chat
		if err := json.Unmarshal(params.Chat, &chat); err != nil || chat.ID == "" {
			badRequest("invalid chat")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.CreateChatRow(chat); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_upsert_project":
		var params struct {
			Project json.RawMessage `json:"project"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			len(params.Project) == 0 || string(params.Project) == "null" {
			badRequest("project required")
			return
		}

		var wire core.ProjectWire
		if err := json.Unmarshal(params.Project, &wire); err != nil || wire.ID == "" {
			badRequest("invalid project")
			return
		}
		project := wire.Project
		project.HostID = wire.HostID
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.UpsertProject(project); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_rebind_chat":
		var params struct {
			ChatID string `json:"chat_id"`
			HostID string `json:"host_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		if err := b.RebindChatHost(params.ChatID, params.HostID); err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, map[string]any{})

	case "chat.doc_rebind_project":
		var params struct {
			ProjectID string `json:"project_id"`
			HostID    string `json:"host_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		moved, err := b.RebindProjectHost(params.ProjectID, params.HostID)
		if err != nil {
			fail(err)
			return
		}
		c.respond(req.ID, struct {
			Moved []string `json:"moved"`
		}{Moved: nonNilStrings(moved)})

	case "chat.doc_meta":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		chat, found := b.ChatDocMeta(params.ChatID)
		result := struct {
			Chat core.Chat `json:"chat"`
			OK   bool      `json:"ok"`
		}{Chat: chat, OK: found}
		c.respond(req.ID, result)

	case "chat.doc_list":
		b, ok := backend()
		if !ok {
			return
		}
		chats := b.ChatDocList()
		if chats == nil {
			chats = []core.Chat{}
		}
		c.respond(req.ID, struct {
			Chats []core.Chat `json:"chats"`
		}{Chats: chats})

	case "project.doc_list":
		b, ok := backend()
		if !ok {
			return
		}
		projects := b.ProjectDocList()
		if projects == nil {
			projects = []core.Project{}
		}

		c.respond(req.ID, struct {
			Projects []core.ProjectWire `json:"projects"`
		}{Projects: core.ProjectWireList(projects)})

	case "chat.doc_host_binding":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		hostID, name := b.ChatDocHostBinding(params.ProjectID)
		c.respond(req.ID, struct {
			HostID string `json:"host_id"`
			Name   string `json:"name"`
		}{HostID: hostID, Name: name})

	case "project.doc_host_binding":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		c.respond(req.ID, struct {
			HostID string `json:"host_id"`
		}{HostID: b.ProjectDocHostBinding(params.ProjectID)})

	case "project.doc_deleted":
		var params struct {
			ProjectID string `json:"project_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
			badRequest("project_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		c.respond(req.ID, struct {
			Deleted bool `json:"deleted"`
		}{Deleted: b.ProjectDocDeleted(params.ProjectID)})

	case "host.doc_name":
		var params struct {
			HostID string `json:"host_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.HostID == "" {
			badRequest("host_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		c.respond(req.ID, struct {
			Name string `json:"name"`
		}{Name: b.HostDocName(params.HostID)})

	case "chat.doc_title":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			badRequest("chat_id required")
			return
		}
		b, ok := backend()
		if !ok {
			return
		}
		title, found := b.ChatDocTitle(params.ChatID)
		c.respond(req.ID, struct {
			Title string `json:"title"`
			OK    bool   `json:"ok"`
		}{Title: title, OK: found})

	default:
		c.respondError(req.ID, "unsupported", req.Method+" is not supported")
	}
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
	switch req.Method {
	case LocalMobileMethod:
		c.handleLocalMobile(req)

	case "git.watch":
		c.serveGitWatch(req)
	case "git.unwatch":
		c.stopGitWatch()
		c.respond(req.ID, map[string]any{})

	case "screen_cast.windows":
		c.respondScreenCastWindows(req.ID)
	case "screen_cast.apps":
		c.respondScreenCastApps(req.ID)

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
		var resolveImages func([]ChatItem)
		var settings ChatSettings
		var settingsErr error
		var callErr error
		seq := c.chatOpenSeq.Add(1)
		s.callUIAsync(func() {
			if err := s.backend.SubscribeChat(params.ChatID); err != nil {
				callErr = err
				return
			}
			snapshot, resolveImages, callErr = captureChat(s.backend, params.ChatID)
			if callErr != nil {
				return
			}
			settings, settingsErr = s.backend.ChatSettings(params.ChatID)
		}, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			snapshot = completeChatSnapshot(params.ChatID, snapshot, resolveImages)
			c.chatSendMu.Lock()
			if c.chatOpenSeq.Load() != seq {
				c.respond(req.ID, map[string]any{})
				c.chatSendMu.Unlock()
				return
			}
			c.setChat(params.ChatID, snapshot.Version)
			c.respond(req.ID, map[string]any{})
			s.pushChatOpen(c, params.ChatID, snapshot, params.HaveVersion, params.SyncEpoch)
			if settingsErr == nil {
				c.pushSettings(params.ChatID, settings, true)
			}
			c.chatSendMu.Unlock()
		})

	case "chat.close":
		c.chatOpenSeq.Add(1)
		c.chatSendMu.Lock()
		c.setChat("", 0)
		c.respond(req.ID, map[string]any{})
		c.chatSendMu.Unlock()

	case "chat.ack":
		var params struct {
			ChatID  string `json:"chat_id"`
			Version uint64 `json:"version"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		c.respond(req.ID, map[string]any{})
		s.ackChat(c, params.ChatID, params.Version)

	case "chat.mark_read":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		reader, ok := s.backend.(ChatReadBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat read state is not supported")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = reader.MarkChatRead(params.ChatID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "chat.doc_delete":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		deleter, ok := s.backend.(ChatDocDeleteBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat doc delete is not supported")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = deleter.DeleteChatDoc(params.ChatID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "docs.get", "chat.doc_meta", "chat.doc_list", "project.doc_list":
		go s.handleChatDocChannel(c, req)

	case "docs.set",
		"chat.doc_append", "chat.doc_set_text", "chat.doc_set_fields", "chat.doc_retry",
		"chat.doc_create_row", "chat.doc_upsert_project", "chat.doc_rebind_chat",
		"chat.doc_rebind_project", "chat.doc_host_binding", "project.doc_host_binding",
		"project.doc_deleted", "host.doc_name", "chat.doc_title":
		go func() {
			c.docWriteMu.Lock()
			defer c.docWriteMu.Unlock()
			s.handleChatDocChannel(c, req)
		}()

	case "chat.send":
		var params struct {
			ChatID      string                 `json:"chat_id"`
			Text        string                 `json:"text"`
			ItemID      string                 `json:"item_id"`
			ClientMsgID string                 `json:"client_msg_id"`
			Images      []ChatImageUpload      `json:"images"`
			Attachments []ChatAttachmentUpload `json:"attachments"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		if params.ItemID != "" && !validChatItemID(params.ItemID) {
			c.respondError(req.ID, "bad_request", "invalid item_id")
			return
		}
		if params.ClientMsgID != "" && !validChatItemID(params.ClientMsgID) {
			c.respondError(req.ID, "bad_request", "invalid client_msg_id")
			return
		}
		if msg := chatSendError(params.Text, params.Images, params.Attachments); msg != "" {
			c.respondError(req.ID, "bad_request", msg)
			return
		}
		if params.ClientMsgID != "" && s.isClientMsgSeen(params.ChatID, params.ClientMsgID) {
			c.respond(req.ID, map[string]any{})
			return
		}
		c.callSyncUIAsync(req, 0, func() error {
			if params.ClientMsgID != "" && s.isClientMsgSeen(params.ChatID, params.ClientMsgID) {
				return nil
			}
			err := s.backend.Send(params.ChatID, params.Text, params.ItemID, params.Images, params.Attachments)
			if err == nil && params.ClientMsgID != "" {
				s.markClientMsgSeen(params.ChatID, params.ClientMsgID)
			}
			return err
		}, func(ok bool, callErr error) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "chat.interrupt":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = s.backend.InterruptChat(params.ChatID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "chat.commands":
		var params struct {
			ChatID    string `json:"chat_id"`
			ProjectID string `json:"project_id"`
			Engine    string `json:"engine"`
			Refresh   bool   `json:"refresh"`
		}
		if err := decodeParams(req.Params, &params); err != nil || (params.ChatID == "" && params.ProjectID == "" && params.Engine == "") {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		backend, ok := s.backend.(ChatCommandsBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.commands is unavailable")
			return
		}

		go c.serveChatCommands(req.ID, backend, params.ChatID, params.ProjectID, params.Engine, params.Refresh)

	case "chat.btw.send":
		var params struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" || strings.TrimSpace(params.Text) == "" {
			c.respondError(req.ID, "bad_request", "chat_id and text required")
			return
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = backend.SendChatBtw(params.ChatID, params.Text) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "chat.btw.interrupt":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = backend.InterruptChatBtw(params.ChatID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "chat.btw.close":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		backend, ok := s.backend.(ChatBtwBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.btw is unavailable")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = backend.CloseChatBtw(params.ChatID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "chat.restart", "chat.refresh_models":
		var params struct {
			ChatID string `json:"chat_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		var action func(string) error
		if req.Method == "chat.refresh_models" {
			if backend, ok := s.backend.(interface{ RefreshChatModels(string) error }); ok {
				action = backend.RefreshChatModels
			}
		} else if backend, ok := s.backend.(ChatRestartBackend); ok {
			action = backend.RestartChat
		}
		if action == nil {
			c.respondError(req.ID, "unsupported", req.Method+" is unavailable")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = action(params.ChatID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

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
		s.callUIAsync(func() { settings, callErr = s.backend.ChatSettings(params.ChatID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, settings)
		})

	case "chat.set_model", "chat.set_effort", "chat.set_permission", "chat.set_engine":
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
			setter = s.backend.SetChatEffort
		case "chat.set_engine":
			if !validEngineValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown engine")
				return
			}
			setter = s.backend.SetChatEngine
		default:
			if !validPermissionModeValue(params.Value) {
				c.respondError(req.ID, "bad_request", "unknown permission mode")
				return
			}
			setter = s.backend.SetChatPermission
		}
		var settings ChatSettings
		var callErr error
		var unknownEffort bool
		s.callUIAsync(func() {
			if req.Method == "chat.set_effort" && !validEffortValue(params.Value) {
				current, err := s.backend.ChatSettings(params.ChatID)
				if err != nil {
					callErr = err
					return
				}
				if current.Engine != "codex" || !slices.ContainsFunc(current.Efforts, func(choice ChatSettingsChoice) bool {
					return choice.Value == params.Value
				}) {
					unknownEffort = true
					return
				}
			}
			if err := setter(params.ChatID, params.Value); err != nil {
				callErr = err
				return
			}
			settings, callErr = s.backend.ChatSettings(params.ChatID)
		}, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if unknownEffort {
				c.respondError(req.ID, "bad_request", "unknown effort")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, settings)
		})

	case "chat.new":
		var params struct {
			ProjectID string           `json:"project_id"`
			ChatID    string           `json:"chat_id"`
			Title     string           `json:"title"`
			AutoTitle *bool            `json:"auto_title"`
			Settings  *NewChatSettings `json:"settings"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		params.ChatID = strings.ToLower(strings.TrimSpace(params.ChatID))
		if params.ChatID != "" && !validClientChatID(params.ChatID) {
			c.respondError(req.ID, "bad_request", "invalid chat_id")
			return
		}
		if settings := params.Settings; settings != nil {
			if settings.Engine != nil {
				value := strings.ToLower(strings.TrimSpace(*settings.Engine))
				if value != "" && !validEngineValue(value) {
					c.respondError(req.ID, "bad_request", "unknown engine")
					return
				}
			}
			if settings.Mode != nil {
				value := strings.TrimSpace(*settings.Mode)
				if value != "" && !validPermissionModeValue(value) {
					c.respondError(req.ID, "bad_request", "unknown permission mode")
					return
				}
			}
		}
		var chatID string
		var callErr error
		onDone := func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{"chat_id": chatID})
		}
		if creator, ok := s.backend.(ClientChatCreator); ok {
			s.callUIAsync(func() {
				chatID, callErr = creator.CreateChat(NewChatParams{
					ProjectID: params.ProjectID,
					ChatID:    params.ChatID,
					Title:     params.Title,
					AutoTitle: params.AutoTitle,
					Settings:  params.Settings,
				})
			}, onDone)
		} else {
			s.callUIAsync(func() { chatID, callErr = s.backend.NewChat(params.ProjectID) }, onDone)
		}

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
		s.callUIAsync(func() {
			callErr = s.backend.ResolveApproval(params.ChatID, params.PermissionID, params.Allow)
		}, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "chat.answer_question":
		var params struct {
			ChatID       string            `json:"chat_id"`
			PermissionID int               `json:"permission_id"`
			Answers      map[string]string `json:"answers"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" {
			c.respondError(req.ID, "bad_request", "chat_id required")
			return
		}
		if len(params.Answers) == 0 {
			c.respondError(req.ID, "bad_request", "answers required")
			return
		}
		var callErr error
		s.callUIAsync(func() {
			callErr = s.backend.AnswerQuestion(params.ChatID, params.PermissionID, params.Answers)
		}, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

	case "run.interrupt":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.RunID == "" {
			c.respondError(req.ID, "bad_request", "run_id required")
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = s.backend.Interrupt(params.RunID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, map[string]any{})
		})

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

	case "terminal.attach", "shell.attach":

		runID, params, ok := c.terminalAttachParams(req)
		if !ok {
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}
		attach := func() (ShellAttachResult, error) {
			return sessions.Attach(c.id, runID, params.Cols, params.Rows)
		}
		if terminalAttachRunsOffUI(runID) {

			go func() {
				result, err := attach()
				if err != nil {
					c.respondError(req.ID, errorCode(err), err.Error())
					return
				}
				c.respondTerminalAttach(req.ID, runID, result)
			}()
			return
		}

		var result ShellAttachResult
		var callErr error
		if !s.callUI(func() { result, callErr = attach() }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respondTerminalAttach(req.ID, runID, result)

	case "terminal.raw", "shell.raw":
		var params struct {
			RunID string `json:"run_id"`
			Data  []byte `json:"data"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return
		}
		if len(params.Data) == 0 {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		if len(params.Data) > MaxShellRawBytes {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("data exceeds %d KiB", MaxShellRawBytes>>10))
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}
		data := params.Data
		var callErr error
		if !s.callUI(func() { callErr = sessions.Raw(c.id, runID, data) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.resize", "shell.resize":
		var params struct {
			RunID string `json:"run_id"`
			Cols  int    `json:"cols"`
			Rows  int    `json:"rows"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return
		}
		if params.Cols <= 0 || params.Rows <= 0 || params.Cols > MaxShellCols || params.Rows > MaxShellRows {
			c.respondError(req.ID, "bad_request", "cols and rows must be a terminal size")
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}
		cols, rows := params.Cols, params.Rows
		var callErr error
		if !s.callUI(func() { callErr = sessions.Resize(c.id, runID, cols, rows) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
		if callErr != nil {
			c.respondError(req.ID, errorCode(callErr), callErr.Error())
			return
		}
		c.respond(req.ID, map[string]any{})

	case "terminal.detach", "shell.detach":
		var params struct {
			RunID string `json:"run_id"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		runID, ok := c.terminalRunID(req, params.RunID)
		if !ok {
			return
		}
		sessions, ok := TerminalSessions(s.backend)
		if !ok || !sessions.Serves(runID) {
			c.respondError(req.ID, "unsupported", terminalUnsupported(runID))
			return
		}

		c.clearTerminalAttach(runID)
		if !s.callUI(func() { sessions.Detach(c.id, runID) }) {
			c.respondError(req.ID, "not_ready", "desktop is busy")
			return
		}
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

		go func() {
			result, err := s.backend.ChatImage(params.ChatID, params.ItemID, params.Index)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}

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

	case "chat.file":
		var params struct {
			ChatID string `json:"chat_id"`
			Path   string `json:"path"`
		}
		if err := decodeParams(req.Params, &params); err != nil || params.ChatID == "" ||
			strings.TrimSpace(params.Path) == "" {
			c.respondError(req.ID, "bad_request", "chat_id and path required")
			return
		}
		fileBackend, ok := s.backend.(ChatFileBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "chat.file is unavailable")
			return
		}
		go func() {
			result, err := fileBackend.ChatFile(params.ChatID, params.Path)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			result = clampChatFileResult(result)
			raw, err := json.Marshal(response{ID: req.ID, OK: true, Result: result})
			if err != nil || len(raw)+aeadTagSize > MaxFrameSize {
				c.respondError(req.ID, errorCode(ErrUnsupported), "file response exceeds one frame")
				return
			}
			c.send(raw)
		}()

	case "blob.check":
		var params struct {
			IDs []string `json:"ids"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "ids must be an array")
			return
		}
		if len(params.IDs) > MaxBlobCheckIDs {
			c.respondError(req.ID, "bad_request", fmt.Sprintf("at most %d blob ids", MaxBlobCheckIDs))
			return
		}
		for _, id := range params.IDs {
			if !ValidBlobID(id) {
				c.respondError(req.ID, "bad_request", "invalid blob id")
				return
			}
		}
		var missing []string
		var callErr error
		s.callUIAsync(func() { missing, callErr = s.backend.BlobCheck(params.IDs) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, BlobCheckResult{Missing: nonNilStrings(missing)})
		})

	case "blob.put":
		var params struct {
			ID         string `json:"id"`
			TransferID string `json:"transfer_id"`
			Seq        uint64 `json:"seq"`
			Final      bool   `json:"final"`
			Data       []byte `json:"data"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed blob.put params")
			return
		}
		if !ValidBlobID(params.ID) {
			c.respondError(req.ID, "bad_request", "invalid blob id")
			return
		}
		if params.TransferID == "" || len(params.TransferID) > 128 {
			c.respondError(req.ID, "bad_request", "transfer_id required")
			return
		}
		if len(params.Data) == 0 {
			c.respondError(req.ID, "bad_request", "chunk has no data")
			return
		}
		if len(params.Data) > MaxBlobPutChunkBytes {
			c.respondError(req.ID, "bad_request",
				fmt.Sprintf("chunk exceeds %d KiB", MaxBlobPutChunkBytes>>10))
			return
		}
		c.blobMu.Lock()
		assembled, err := c.addBlobChunk(params.ID, params.TransferID, params.Seq, params.Final, params.Data)
		c.blobMu.Unlock()
		if err != nil {
			c.respondError(req.ID, "bad_request", err.Error())
			return
		}
		if !params.Final {
			c.respond(req.ID, BlobPutResult{Received: params.Seq})
			return
		}
		var callErr error
		s.callUIAsync(func() { callErr = s.backend.BlobPut(params.ID, assembled) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, BlobPutResult{Received: params.Seq})
		})

	case "blob.get":
		var params struct {
			ID     string `json:"id"`
			Offset int64  `json:"offset"`
			Max    int64  `json:"max"`
		}
		if err := decodeParams(req.Params, &params); err != nil ||
			params.Offset < 0 || params.Max < 0 {
			c.respondError(req.ID, "bad_request", "id, offset and max required")
			return
		}
		if !ValidBlobID(params.ID) {
			c.respondError(req.ID, "bad_request", "invalid blob id")
			return
		}
		max := params.Max
		if max <= 0 || max > MaxBlobGetBytes {
			max = MaxBlobGetBytes
		}
		var page BlobGetResult
		var callErr error
		s.callUIAsync(func() { page, callErr = s.backend.BlobGet(params.ID, params.Offset, int(max)) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}

			if len(page.Data) > MaxBlobGetBytes {
				c.respondError(req.ID, errorCode(ErrUnsupported), "blob page exceeds the frame budget")
				return
			}
			c.respond(req.ID, page)
		})

	case "sync":
		go func() {
			c.syncMu.Lock()
			defer c.syncMu.Unlock()
			var params struct {
				Messages     []localsync.Message `json:"messages"`
				MessagesZstd []byte              `json:"messages_zstd"`
				AcceptZstd   bool                `json:"accept_zstd"`
			}
			if err := decodeParams(req.Params, &params); err != nil {
				c.respondError(req.ID, "bad_request", "messages must be an array of sync messages")
				return
			}
			if len(params.MessagesZstd) > 0 {
				decoded, err := DecodeSyncMessagesZstd(params.MessagesZstd)
				if err != nil {
					c.respondError(req.ID, "bad_request", err.Error())
					return
				}
				params.Messages = decoded
			}
			deviceID := c.authenticatedDeviceID()
			if deviceID == "" {
				c.respondError(req.ID, "not_ready", "connection is not authenticated")
				return
			}

			if len(params.MessagesZstd) == 0 && params.Messages != nil && len(params.Messages) == 0 {
				result := c.drainSyncPage(params.AcceptZstd)
				result.SyncEpoch = s.syncEpoch
				c.respond(req.ID, result)
				return
			}
			if c.syncReplyPending() {
				c.respondError(req.ID, "bad_request", "drain the previous sync reply first")
				return
			}

			trusted := c.local || (s.cfg.TrustedDevice != nil && s.cfg.TrustedDevice(deviceID))
			policy := localsync.Policy{
				Epoch:       s.syncEpoch,
				Trusted:     trusted,
				BindAuthors: !trusted,
			}
			var out []localsync.Message
			var ok bool
			var callErr error
			if concurrent, isConcurrent := s.backend.(ConcurrentSyncBackend); isConcurrent {
				const slow = 250 * time.Millisecond
				ok = true
				start := time.Now()
				out, callErr = concurrent.SyncWithPolicy(deviceID, policy, params.Messages)
				elapsed := time.Since(start)
				if elapsed >= slow || callErr != nil {
					code := "ok"
					if callErr != nil {
						code = errorCode(callErr)
					}
					s.logf("rpc method=%s client=%s id=%d conn=%s messages=%d params_bytes=%d status=completed code=%s ui_queue_ms=0 ui_exec_ms=%d",
						req.Method, syncTrace(req.Trace), req.ID, c.id, len(params.Messages), len(req.Params), code, elapsed.Milliseconds())
				}
			} else {
				ok, callErr = c.callSyncUI(req, len(params.Messages), func() error {
					if policyBackend, ok := s.backend.(SyncPolicyBackend); ok {
						policyBackend.SetSyncPolicy(deviceID, policy)
					}
					var err error
					out, err = s.backend.Sync(deviceID, params.Messages)
					return err
				})
			}
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}

			for _, msg := range params.Messages {
				if msg.Type != localsync.TypeHello {
					continue
				}
				var hello localsync.Hello
				if err := msg.Decode(&hello); err != nil || hello.DeviceID == "" {
					continue
				}
				c.mu.Lock()
				c.docDeviceID = hello.DeviceID
				c.mu.Unlock()
			}
			result, err := c.queueSyncReply(out, params.AcceptZstd)
			if err != nil {
				c.respondError(req.ID, errorCode(err), err.Error())
				return
			}
			result.SyncEpoch = s.syncEpoch
			c.respond(req.ID, result)
		}()

	case "bot.board":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return
		}
		projectID, ok := c.botProjectParam(req)
		if !ok {
			return
		}
		var result BotBoardResult
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.BotBoard(projectID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, normalizeBotBoard(result))
		})

	case "bot.goals":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return
		}
		projectID, ok := c.botProjectParam(req)
		if !ok {
			return
		}
		var result BotGoalsResult
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.BotGoals(projectID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, clampBotGoals(result))
		})

	case "bot.memory":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return
		}
		projectID, ok := c.botProjectParam(req)
		if !ok {
			return
		}
		var result BotMemoryResult
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.BotMemory(projectID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, clampBotMemory(result))
		})

	case "bot.memory.save", "bot.memory.delete":
		backend, ok := s.backend.(BotMemoryEditor)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot edit bot memory")
			return
		}
		var edit BotMemoryEdit
		deleting := req.Method == "bot.memory.delete"
		if err := decodeParams(req.Params, &edit); err != nil || strings.TrimSpace(edit.HomeID) == "" || strings.TrimSpace(edit.BotID) == "" || (deleting && strings.TrimSpace(edit.ID) == "") || (!deleting && (strings.TrimSpace(edit.Body) == "" || len(edit.Body) > BotBodyMaxBytes)) {
			c.respondError(req.ID, "bad_request", "invalid bot memory edit")
			return
		}
		var result BotMemorySaved
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.EditBotMemory(edit, deleting) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "host is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, result)
		})

	case "bot.rename":
		backend, ok := s.backend.(BotRenamer)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot rename the project bot")
			return
		}
		chatID, name, ok := c.botRenameParam(req)
		if !ok {
			return
		}
		var result BotRenameResult
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.RenameBot(chatID, name) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, result)
		})

	case "bot.create":
		backend, ok := s.backend.(BotCreator)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot create project bots")
			return
		}
		projectID, name, instructions, model, ok := c.botCreateParam(req)
		if !ok {
			return
		}
		var result BotCreateResult
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.CreateProjectBot(projectID, name, instructions, model) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, result)
		})

	case "bot.owner":
		backend, ok := s.backend.(BotOwnerSetter)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot assign bots")
			return
		}
		projectID, homeID, botID, ok := c.botOwnerParam(req)
		if !ok {
			return
		}
		var result BotOwnerResult
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.SetBotOwner(projectID, homeID, botID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, result)
		})

	case "bot.delete":
		backend, ok := s.backend.(BotDeleter)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot delete bots")
			return
		}
		homeID, botID, ok := c.botDeleteParam(req)
		if !ok {
			return
		}
		var result BotDeleteResult
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.DeleteBot(homeID, botID) }, func(ok bool) {
			if !ok {
				c.respondError(req.ID, "not_ready", "desktop is busy")
				return
			}
			if callErr != nil {
				c.respondError(req.ID, errorCode(callErr), callErr.Error())
				return
			}
			c.respond(req.ID, result)
		})

	case "preview.open":
		var params PreviewOpenParams
		if err := decodeParams(req.Params, &params); err != nil {
			c.respondError(req.ID, "bad_request", "malformed params")
			return
		}
		result, err := s.openPreviewProxy(params.Host, params.Port, c.remoteAddr)
		if err != nil {
			c.respondError(req.ID, previewErrorCode(err), err.Error())
			return
		}
		s.logf("conn %s ip=%s: preview.open target=%s:%d url=%s tailscale=%v", c.id, c.remoteAddr, params.Host, params.Port, result.URL, result.Tailscale)
		c.respond(req.ID, result)

	case "ping":
		c.respond(req.ID, map[string]any{"server_ms": time.Now().UnixMilli()})

	default:
		c.respondError(req.ID, "bad_request", "unknown method")
	}
}

func (s *Server) openPreviewProxy(host string, port int, clientAddr string) (PreviewOpenResult, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return PreviewOpenResult{}, errors.New("remote: server closed")
	}
	if s.previewProxies == nil {
		s.previewProxies = newPreviewProxyManager()
	}
	mgr := s.previewProxies
	bindOverride := s.previewBindIP
	s.mu.Unlock()
	return mgr.open(context.Background(), host, port, bindOverride, previewClientIP(clientAddr))
}

func previewClientIP(remoteAddr string) net.IP {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return nil
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		trimmed = host
	}
	ip := net.ParseIP(strings.Trim(trimmed, "[]"))
	if ip4 := ip.To4(); ip4 != nil {
		return ip4
	}
	return ip
}

func previewErrorCode(err error) string {
	switch {
	case errors.Is(err, errPreviewBadTarget):
		return "bad_request"
	case errors.Is(err, errPreviewNoAddress):
		return "no_preview_address"
	case errors.Is(err, errPreviewTargetUnavailable):
		return "target_unavailable"
	default:
		return "internal"
	}
}

func (c *conn) botProjectParam(req request) (string, bool) {
	var params struct {
		ProjectID string `json:"project_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", false
	}
	projectID := strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return "", false
	}
	return projectID, true
}

func (c *conn) botCreateParam(req request) (projectID, name, instructions, model string, ok bool) {
	var params struct {
		ProjectID    string `json:"project_id"`
		Name         string `json:"name"`
		Instructions string `json:"instructions"`
		Model        string `json:"model"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", "", "", false
	}
	projectID = strings.TrimSpace(params.ProjectID)
	return projectID, params.Name, params.Instructions, params.Model, true
}

func (c *conn) botOwnerParam(req request) (projectID, homeID, botID string, ok bool) {
	var params struct {
		ProjectID string `json:"project_id"`
		HomeID    string `json:"home_id"`
		BotID     string `json:"bot_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", "", false
	}
	projectID = strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return "", "", "", false
	}
	return projectID, strings.TrimSpace(params.HomeID), strings.TrimSpace(params.BotID), true
}

func (c *conn) botDeleteParam(req request) (homeID, botID string, ok bool) {
	var params struct {
		HomeID string `json:"home_id"`
		BotID  string `json:"bot_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", false
	}
	homeID = strings.TrimSpace(params.HomeID)
	if homeID == "" {
		c.respondError(req.ID, "bad_request", "home_id required")
		return "", "", false
	}
	return homeID, strings.TrimSpace(params.BotID), true
}

func (c *conn) botRenameParam(req request) (chatID, name string, ok bool) {
	var params struct {
		ChatID string `json:"chat_id"`
		Name   string `json:"name"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", false
	}
	chatID = strings.TrimSpace(params.ChatID)
	if chatID == "" {
		c.respondError(req.ID, "bad_request", "chat_id required")
		return "", "", false
	}
	return chatID, params.Name, true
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
