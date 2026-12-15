package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/localsync"
	"jijm/internal/remote"
)

// remoteHostTestApproval records one approval.resolve the host received.
type remoteHostTestApproval struct {
	ChatID       string
	PermissionID int
	Allow        bool
}

// remoteHostTestQuestion records one chat.answer_question the host received.
type remoteHostTestQuestion struct {
	ChatID       string
	PermissionID int
	Answers      map[string]string
}

// remoteHostTestBackend answers the transport's ordinary methods with the
// zero value and delegates "sync" to a real engine over a document service,
// exactly like App.Sync does. The chat methods serve one snapshot for the
// live-link tests and record every decision they receive; non-chat methods
// stay unused.
type remoteHostTestBackend struct {
	remote.Backend // nil: methods the live tests never call
	svc            *localDocsService

	mu      sync.Mutex
	engines map[string]*localsync.Engine
	calls   int

	chatSnapshot remote.ChatSnapshot
	snapshot     remote.Snapshot
	// chatSnapshots overrides chatSnapshot for one chat id, so a host with
	// two chats can serve a different projection to each.
	chatSnapshots map[string]remote.ChatSnapshot
	// chatGate blocks the next Chat call until released, so a test can hold
	// chat.open in flight and observe the link before its projection lands.
	chatGate        chan struct{}
	chatSettings    remote.ChatSettings
	unknownChats    map[string]bool
	chatOpened      []string
	approvals       []remoteHostTestApproval
	questions       []remoteHostTestQuestion
	interrupts      []string
	chatStops       []string
	restarts        []string
	restartErr      error
	permissions     []string
	models          []string
	efforts         []string
	engineSets      []string
	approvalErr     error
	questionErr     error
	sent            []string
	sentImages      [][]remote.ChatImageUpload
	sentAttachments [][]remote.ChatAttachmentUpload
	newChats        []string
	createdChats    []remote.NewChatParams
	onCreateChat    func(remote.NewChatParams)
	onSend          func(chatID, text string)
	onPresentation  func(chatID string, want remote.ChatPresentation) error
	// syncErr makes every Sync call fail with err. It fails the session while
	// leaving the transport and the connection healthy, so a test can tell a
	// session error from a transport error.
	syncErr error

	chatCommands      map[string]remote.ChatCommandsResult
	commandRefreshes  []string
	commandReads      []string
	onCommandsRefresh func(chatID string)
	projectCommands   map[string]remote.ChatCommandsResult
	projectCmdRefresh []string
	onProjectCommands func(projectID, engine string)
}

func newRemoteHostTestBackend(svc *localDocsService) *remoteHostTestBackend {
	return &remoteHostTestBackend{svc: svc, engines: make(map[string]*localsync.Engine)}
}

// setChatSnapshot installs the projection chat.open and Publish serve for
// every chat without an explicit override.
func (b *remoteHostTestBackend) setChatSnapshot(snapshot remote.ChatSnapshot) {
	b.mu.Lock()
	b.chatSnapshot = snapshot
	b.mu.Unlock()
}

// setChatSnapshotFor installs one chat's projection, so a test can tell two
// chats on the same host apart.
func (b *remoteHostTestBackend) setChatSnapshotFor(chatID string, snapshot remote.ChatSnapshot) {
	b.mu.Lock()
	if b.chatSnapshots == nil {
		b.chatSnapshots = make(map[string]remote.ChatSnapshot)
	}
	b.chatSnapshots[chatID] = snapshot
	b.mu.Unlock()
}

// holdChat makes the next Chat call block until release runs, so a test can
// observe the link between a fresh connection and its first projection.
func (b *remoteHostTestBackend) holdChat() (release func()) {
	b.mu.Lock()
	gate := make(chan struct{})
	b.chatGate = gate
	b.mu.Unlock()
	return func() { close(gate) }
}

// setApprovalError makes every approval.resolve fail with err.
func (b *remoteHostTestBackend) setApprovalError(err error) {
	b.mu.Lock()
	b.approvalErr = err
	b.mu.Unlock()
}

// setSyncError makes every Sync call fail with err. It fails the session while
// leaving the transport and the connection healthy, so a test can tell a
// session error from a transport error.
func (b *remoteHostTestBackend) setSyncError(err error) {
	b.mu.Lock()
	b.syncErr = err
	b.mu.Unlock()
}

func (b *remoteHostTestBackend) setSnapshot(s remote.Snapshot) {
	b.mu.Lock()
	b.snapshot = s
	b.mu.Unlock()
}

func (b *remoteHostTestBackend) Snapshot() remote.Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snapshot
}

func (b *remoteHostTestBackend) setUnknownChat(chatID string, unknown bool) {
	b.mu.Lock()
	if b.unknownChats == nil {
		b.unknownChats = make(map[string]bool)
	}
	if unknown {
		b.unknownChats[chatID] = true
	} else {
		delete(b.unknownChats, chatID)
	}
	b.mu.Unlock()
}

func (b *remoteHostTestBackend) SubscribeChat(chatID string) error {
	b.mu.Lock()
	b.chatOpened = append(b.chatOpened, chatID)
	unknown := b.unknownChats[chatID]
	b.mu.Unlock()
	if unknown {
		return remote.ErrUnknownChat
	}
	return nil
}

func (b *remoteHostTestBackend) Chat(chatID string) (remote.ChatSnapshot, error) {
	b.mu.Lock()
	gate := b.chatGate
	b.chatGate = nil
	snapshot := b.chatSnapshot
	if s, ok := b.chatSnapshots[chatID]; ok {
		snapshot = s
	}
	b.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return snapshot, nil
}

func (b *remoteHostTestBackend) Send(chatID, text, itemID string, images []remote.ChatImageUpload, attachments []remote.ChatAttachmentUpload) error {
	b.mu.Lock()
	if b.unknownChats[chatID] {
		b.mu.Unlock()
		return remote.ErrUnknownChat
	}
	b.sent = append(b.sent, text)
	b.sentImages = append(b.sentImages, append([]remote.ChatImageUpload(nil), images...))
	b.sentAttachments = append(b.sentAttachments, append([]remote.ChatAttachmentUpload(nil), attachments...))
	id := fmt.Sprintf("%016x", len(b.sent))
	item := remote.ChatItem{
		ID: id, Kind: "user", Text: text, HasImages: len(images) > 0,
		HasAttachments: len(attachments) > 0,
	}
	snapshot := b.chatSnapshot
	snapshot.Version++
	snapshot.Items = append(snapshot.Items, item)
	b.chatSnapshot = snapshot
	if b.chatSnapshots != nil {
		if perChat, ok := b.chatSnapshots[chatID]; ok {
			perChat.Version++
			perChat.Items = append(perChat.Items, item)
			b.chatSnapshots[chatID] = perChat
		}
	}
	hook := b.onSend
	b.mu.Unlock()
	if hook != nil {
		hook(chatID, text)
	}
	return nil
}

func (b *remoteHostTestBackend) NewChat(projectID string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.newChats = append(b.newChats, projectID)
	return "abcdef31", nil
}

func (b *remoteHostTestBackend) CreateChat(params remote.NewChatParams) (string, error) {
	b.mu.Lock()
	b.newChats = append(b.newChats, params.ProjectID)
	b.createdChats = append(b.createdChats, params)
	id := strings.ToLower(strings.TrimSpace(params.ChatID))
	if id == "" {
		id = "abcdef31"
	}
	delete(b.unknownChats, id)
	hook := b.onCreateChat
	b.mu.Unlock()
	if hook != nil {
		hook(params)
	}
	return id, nil
}

func (b *remoteHostTestBackend) BlobCheck(ids []string) ([]string, error) {
	missing := make([]string, 0)
	for _, id := range ids {
		ok, err := b.svc.BlobStored(id)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

func (b *remoteHostTestBackend) BlobPut(id string, data []byte) error {
	if !remote.ValidBlobID(id) {
		return remote.ErrBlobInvalid
	}
	stored, err := b.svc.PutBlob(data)
	if err != nil {
		return err
	}
	if stored != id {
		return remote.ErrBlobInvalid
	}
	return nil
}

func (b *remoteHostTestBackend) sentTexts() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.sent...)
}

// RestartChat makes the loopback host a host that supports chat.restart, so a
// test can watch the client's restart reach the host and nothing else.
func (b *remoteHostTestBackend) RestartChat(chatID string) error {
	b.mu.Lock()
	b.restarts = append(b.restarts, chatID)
	err := b.restartErr
	b.mu.Unlock()
	return err
}

// restartCalls is the chat ids the host was asked to restart, in order.
func (b *remoteHostTestBackend) restartCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.restarts...)
}

func (b *remoteHostTestBackend) newChatProjects() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.newChats...)
}

func (b *remoteHostTestBackend) ChatSettings(chatID string) (remote.ChatSettings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chatSettings, nil
}

func (b *remoteHostTestBackend) ChatCommandsSnapshot(chatID string) (remote.ChatCommandsResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unknownChats[chatID] {
		return remote.ChatCommandsResult{}, remote.ErrUnknownChat
	}
	b.commandReads = append(b.commandReads, chatID)
	return b.chatCommands[chatID], nil
}

func (b *remoteHostTestBackend) RefreshChatCommands(chatID string) error {
	b.mu.Lock()
	b.commandRefreshes = append(b.commandRefreshes, chatID)
	hook := b.onCommandsRefresh
	b.mu.Unlock()
	if hook != nil {
		hook(chatID)
	}
	return nil
}

func (b *remoteHostTestBackend) ProjectCommandsSnapshot(projectID, engine string) (remote.ChatCommandsResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.projectCommands[projectID+"|"+engine], nil
}

func (b *remoteHostTestBackend) RefreshProjectCommands(projectID, engine string) error {
	b.mu.Lock()
	b.projectCmdRefresh = append(b.projectCmdRefresh, projectID+"|"+engine)
	hook := b.onProjectCommands
	b.mu.Unlock()
	if hook != nil {
		hook(projectID, engine)
	}
	return nil
}

func (b *remoteHostTestBackend) setOnCreateChat(fn func(remote.NewChatParams)) {
	b.mu.Lock()
	b.onCreateChat = fn
	b.mu.Unlock()
}

func (b *remoteHostTestBackend) setOnProjectCommands(fn func(projectID, engine string)) {
	b.mu.Lock()
	b.onProjectCommands = fn
	b.mu.Unlock()
}

func (b *remoteHostTestBackend) setChatCommands(chatID string, result remote.ChatCommandsResult) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.chatCommands == nil {
		b.chatCommands = make(map[string]remote.ChatCommandsResult)
	}
	b.chatCommands[chatID] = result
}

func (b *remoteHostTestBackend) commandRefreshCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.commandRefreshes...)
}

func (b *remoteHostTestBackend) commandSnapshots() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.commandReads...)
}

// SetChatModel records the live model choice the client sent.
func (b *remoteHostTestBackend) SetChatModel(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unknownChats[chatID] {
		return remote.ErrUnknownChat
	}
	b.models = append(b.models, value)
	return nil
}

// SetChatEffort records the live reasoning-effort choice the client sent.
func (b *remoteHostTestBackend) SetChatEffort(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unknownChats[chatID] {
		return remote.ErrUnknownChat
	}
	b.efforts = append(b.efforts, value)
	return nil
}

// SetChatPermission records the live permission-mode choice the client sent.
func (b *remoteHostTestBackend) SetChatPermission(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unknownChats[chatID] {
		return remote.ErrUnknownChat
	}
	b.permissions = append(b.permissions, value)
	b.chatSettings.Mode = value
	return nil
}

// SetChatEngine records the live engine choice and reports it as current,
// the way the real backend persists the switch before answering.
func (b *remoteHostTestBackend) SetChatEngine(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unknownChats[chatID] {
		return remote.ErrUnknownChat
	}
	b.engineSets = append(b.engineSets, value)
	b.chatSettings.Engine = value
	return nil
}

func (b *remoteHostTestBackend) ResolveApproval(chatID string, permissionID int, allow bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.approvals = append(b.approvals, remoteHostTestApproval{
		ChatID: chatID, PermissionID: permissionID, Allow: allow,
	})
	return b.approvalErr
}

func (b *remoteHostTestBackend) AnswerQuestion(chatID string, permissionID int, answers map[string]string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	copied := make(map[string]string, len(answers))
	for question, answer := range answers {
		copied[question] = answer
	}
	b.questions = append(b.questions, remoteHostTestQuestion{
		ChatID: chatID, PermissionID: permissionID, Answers: copied,
	})
	return b.questionErr
}

func (b *remoteHostTestBackend) Interrupt(runID string) error {
	b.mu.Lock()
	b.interrupts = append(b.interrupts, runID)
	b.mu.Unlock()
	return nil
}

func (b *remoteHostTestBackend) InterruptChat(chatID string) error {
	b.mu.Lock()
	b.chatStops = append(b.chatStops, chatID)
	b.mu.Unlock()
	return nil
}

func (b *remoteHostTestBackend) chatInterruptCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.chatStops...)
}

func (b *remoteHostTestBackend) chatOpens() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.chatOpened...)
}

func (b *remoteHostTestBackend) permissionCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.permissions...)
}

func (b *remoteHostTestBackend) modelCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.models...)
}

func (b *remoteHostTestBackend) effortCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.efforts...)
}

func (b *remoteHostTestBackend) engineCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.engineSets...)
}

func (b *remoteHostTestBackend) createdChatCalls() []remote.NewChatParams {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remote.NewChatParams(nil), b.createdChats...)
}

func (b *remoteHostTestBackend) setChatSettings(settings remote.ChatSettings) {
	b.mu.Lock()
	b.chatSettings = settings
	b.mu.Unlock()
}

func (b *remoteHostTestBackend) approvalCalls() []remoteHostTestApproval {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remoteHostTestApproval(nil), b.approvals...)
}

func (b *remoteHostTestBackend) questionCalls() []remoteHostTestQuestion {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]remoteHostTestQuestion, len(b.questions))
	for i, call := range b.questions {
		answers := make(map[string]string, len(call.Answers))
		for question, answer := range call.Answers {
			answers[question] = answer
		}
		out[i] = remoteHostTestQuestion{ChatID: call.ChatID, PermissionID: call.PermissionID, Answers: answers}
	}
	return out
}

func (b *remoteHostTestBackend) interruptCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.interrupts...)
}

func (b *remoteHostTestBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if b.syncErr != nil {
		return nil, b.syncErr
	}
	engine := b.engines[deviceID]
	if engine == nil {
		// The host role serves only the chats bound to it, like App.Sync.
		engine = localsync.New(localstore.NewSyncStore(b.svc, true), b.svc.WorkspaceID(), b.svc.DeviceID())
		b.engines[deviceID] = engine
	}
	var out []localsync.Message
	for _, msg := range messages {
		replies, err := engine.Handle(msg)
		if err != nil {
			return nil, err
		}
		out = append(out, replies...)
	}
	return out, nil
}

func (b *remoteHostTestBackend) syncCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

// startRemoteHostTestServer runs a real remote.Server on loopback whose sync
// method delegates to a real localsync engine over svc.
func startRemoteHostTestServer(t *testing.T, svc *localDocsService, device remote.Device) (*remote.Server, *remoteHostTestBackend, []byte) {
	t.Helper()
	return startRemoteHostTestServerAt(t, svc, device, "127.0.0.1:0")
}

// startRemoteHostTestServerAt starts the same server on a chosen address. A
// fixed port lets a test stop and restart the host on the address its pairing
// record already names.
func startRemoteHostTestServerAt(t *testing.T, svc *localDocsService, device remote.Device, addr string) (*remote.Server, *remoteHostTestBackend, []byte) {
	t.Helper()
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	backend := newRemoteHostTestBackend(svc)
	srv := remote.New(remote.Config{
		Addr:        addr,
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: svc.WorkspaceID(),
		HostID:      svc.DeviceID(),
		HostKind:    "macos",
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	return srv, backend, certPEM
}

// remoteHostURIParts pairs a client device with a running loopback server.
// workspaceID is what the link claims; the host's actual identity is still
// whatever the server was started with.
func remoteHostURIParts(t *testing.T, srv *remote.Server, certPEM []byte, workspaceID, hostID string, device remote.Device) string {
	t.Helper()
	addr, ok := srv.Addr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("server address %T is not UDP", srv.Addr())
	}
	fingerprint, err := remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	uri, err := remote.PairingURI(remote.Pairing{
		Version:         remote.ProtocolVersion,
		DeviceID:        device.ID,
		DeviceName:      "Mac client",
		CertFingerprint: fingerprint,
		PSK:             device.PSK,
		Port:            addr.Port,
		Hosts:           []string{"127.0.0.1"},
		WorkspaceID:     workspaceID,
		HostID:          hostID,
		HostKind:        "macos",
	})
	if err != nil {
		t.Fatalf("PairingURI: %v", err)
	}
	return uri
}

// remoteHostURIForServer builds the link a host generates for itself.
func remoteHostURIForServer(t *testing.T, srv *remote.Server, certPEM []byte, svc *localDocsService, device remote.Device) string {
	t.Helper()
	return remoteHostURIParts(t, srv, certPEM, svc.WorkspaceID(), svc.DeviceID(), device)
}

// newRemoteHostTestManager builds a manager with test-speed timings and a
// registry that is loaded but not yet populated.
func newRemoteHostTestManager(t *testing.T, svc *localDocsService, notices *noticeCollector, cfg remoteHostManagerConfig) *remoteHostManager {
	t.Helper()
	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("registry load: %v", err)
	}
	if cfg.InitialBackoff == 0 {
		cfg.InitialBackoff = 10 * time.Millisecond
	}
	if cfg.MaxBackoff == 0 {
		cfg.MaxBackoff = 80 * time.Millisecond
	}
	if cfg.ReconcileEvery == 0 {
		cfg.ReconcileEvery = 100 * time.Millisecond
	}
	if cfg.TriggerDelay == 0 {
		cfg.TriggerDelay = 5 * time.Millisecond
	}
	if cfg.Notice == nil && notices != nil {
		cfg.Notice = notices.add
	}
	return newRemoteHostManager(reg, svc, cfg)
}

func waitForRemoteHost(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// chatHasText reports whether one chat's materialized rows contain text.
func chatHasText(t *testing.T, svc *localDocsService, chatID, text string) bool {
	t.Helper()
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		return false
	}
	for _, item := range items {
		if item.Text == text {
			return true
		}
	}
	return false
}

// TestRemoteSyncBackoffSchedule pins the doubling and the 30s ceiling.
func TestRemoteSyncBackoffSchedule(t *testing.T) {
	initial := time.Second
	max := 30 * time.Second
	want := []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
		16 * time.Second, 30 * time.Second, 30 * time.Second,
	}
	delay := initial
	for i, expected := range want {
		if delay != expected {
			t.Fatalf("backoff step %d = %v, want %v", i, delay, expected)
		}
		delay = nextRemoteHostBackoff(delay, max)
	}
}

// seedChatBoundToHost applies the workspace rows a host snapshot would carry:
// one project and one chat bound to hostID, written by device.
func seedChatBoundToHost(t *testing.T, svc *localDocsService, device, hostID, projectID, chatID string) {
	t.Helper()
	ops := []doc.Op{
		mustWorkspaceOpForTest(t, device, 1, "project.upsert", map[string]any{
			"id": projectID, "name": "project " + projectID, "host_id": hostID,
			"path": "/src/" + projectID, "created_at": int64(1762764000000),
		}),
		mustWorkspaceOpForTest(t, device, 2, "chat.upsert", map[string]any{
			"id": chatID, "title": "chat " + chatID, "project_id": projectID,
			"host_id": hostID, "created_at": int64(1762764001000),
			"updated_at": int64(1762764001000),
		}),
	}
	if err := svc.SyncApply(syncWorkspaceDoc, ops); err != nil {
		t.Fatalf("seed chat %s bound to %s: %v", chatID, hostID, err)
	}
}

// fixedReplySyncBackend answers every sync batch with a fixed reply and
// records the batches it received, so the paging tests can assert what
// actually crossed the wire without running a document engine.
type fixedReplySyncBackend struct {
	remote.Backend // nil: these tests only use sync
	mu             sync.Mutex
	batches        [][]localsync.Message
	reply          []localsync.Message
}

func (b *fixedReplySyncBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.batches = append(b.batches, append([]localsync.Message(nil), messages...))
	return append([]localsync.Message(nil), b.reply...), nil
}

func (b *fixedReplySyncBackend) received() [][]localsync.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([][]localsync.Message, len(b.batches))
	for i, batch := range b.batches {
		out[i] = append([]localsync.Message(nil), batch...)
	}
	return out
}

// chunkAckSyncBackend models the host engine's chunk handling: it folds
// sync.chunk frames until a transfer completes and only then answers with the
// fixed reply. It records every raw batch so a test can prove the request was
// paged.
type chunkAckSyncBackend struct {
	remote.Backend // nil: these tests only use sync
	mu             sync.Mutex
	batches        [][]localsync.Message
	reassembler    localsync.Reassembler
	reassembled    []byte
	complete       bool
	reply          []localsync.Message
}

func (b *chunkAckSyncBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.batches = append(b.batches, append([]localsync.Message(nil), messages...))
	for _, msg := range messages {
		if msg.Type != localsync.TypeChunk {
			return nil, fmt.Errorf("test backend got %s, want sync.chunk", msg.Type)
		}
		var chunk localsync.Chunk
		if err := msg.Decode(&chunk); err != nil {
			return nil, err
		}
		payload, done, err := b.reassembler.Add(chunk)
		if err != nil {
			return nil, err
		}
		if done {
			b.reassembled = append([]byte(nil), payload...)
			b.complete = true
		}
	}
	if !b.complete {
		return []localsync.Message{}, nil
	}
	return append([]localsync.Message(nil), b.reply...), nil
}

func (b *chunkAckSyncBackend) result() (batches int, payload []byte, complete bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.batches), append([]byte(nil), b.reassembled...), b.complete
}

// startRemoteSyncTestServer runs a real listener over an arbitrary backend.
func startRemoteSyncTestServer(t *testing.T, backend remote.Backend) (*remote.Server, []byte, remote.Device) {
	t.Helper()
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv := remote.New(remote.Config{
		Addr:    "127.0.0.1:0",
		Port:    remote.DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []remote.Device{device},
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	return srv, certPEM, device
}

// dialRemoteTestClient opens a real remote.Client against a loopback server.
func dialRemoteTestClient(t *testing.T, srv *remote.Server, certPEM []byte, device remote.Device, requestTimeout time.Duration) *remote.Client {
	t.Helper()
	addr, ok := srv.Addr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("server address %T is not UDP", srv.Addr())
	}
	fingerprint, err := remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	client, err := remote.Dial(context.Background(), remote.ClientConfig{
		Addrs:           []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(addr.Port))},
		CertFingerprint: fingerprint,
		DeviceID:        device.ID,
		DeviceName:      "Mac client",
		PSK:             device.PSK,
		RequestTimeout:  requestTimeout,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// pagedSyncMessage builds a sync message whose encoded form is about size
// bytes. The payload shape is irrelevant to the paging tests.
func pagedSyncMessage(t *testing.T, size int, tag string) localsync.Message {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"doc": "chat-" + tag,
		"pad": strings.Repeat("x", size),
	})
	if err != nil {
		t.Fatalf("marshal %s message: %v", tag, err)
	}
	return localsync.Message{Type: localsync.TypeOps, Payload: raw}
}
