package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/doc"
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
	// chatSnapshots overrides chatSnapshot for one chat id, so a host with
	// two chats can serve a different projection to each.
	chatSnapshots map[string]remote.ChatSnapshot
	// chatGate blocks the next Chat call until released, so a test can hold
	// chat.open in flight and observe the link before its projection lands.
	chatGate     chan struct{}
	chatSettings remote.ChatSettings
	chatOpened   []string
	approvals    []remoteHostTestApproval
	questions    []remoteHostTestQuestion
	interrupts   []string
	chatStops    []string
	permissions  []string
	models       []string
	efforts      []string
	approvalErr  error
	questionErr  error
	// syncErr makes every Sync call fail with err. It fails the session while
	// leaving the transport and the connection healthy, so a test can tell a
	// session error from a transport error.
	syncErr error

	// chatCommands is the slash-command projection chat.commands serves and
	// Publish pushes, keyed by chat id. commandRefreshes records every
	// RefreshChatCommands the client asked for, so a test can prove one round
	// trip instead of per-keystroke probing.
	chatCommands     map[string]remote.ChatCommandsResult
	commandRefreshes []string
	commandReads     []string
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

func (b *remoteHostTestBackend) Snapshot() remote.Snapshot { return remote.Snapshot{} }

func (b *remoteHostTestBackend) SubscribeChat(chatID string) error {
	b.mu.Lock()
	b.chatOpened = append(b.chatOpened, chatID)
	b.mu.Unlock()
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

func (b *remoteHostTestBackend) ChatSettings(chatID string) (remote.ChatSettings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chatSettings, nil
}

// ChatCommandsSnapshot serves the slash-command state Publish reads every
// tick. The zero value is "not loaded and no error yet", exactly what a host
// answers before its sidecar reports.
func (b *remoteHostTestBackend) ChatCommandsSnapshot(chatID string) (remote.ChatCommandsResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.commandReads = append(b.commandReads, chatID)
	return b.chatCommands[chatID], nil
}

// RefreshChatCommands records the request. A session only starts the work, so
// the answer lands later through setChatCommands or a commands frame.
func (b *remoteHostTestBackend) RefreshChatCommands(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.commandRefreshes = append(b.commandRefreshes, chatID)
	return nil
}

// setChatCommands replaces one chat's slash-command projection, proving the
// next Publish notices the change.
func (b *remoteHostTestBackend) setChatCommands(chatID string, result remote.ChatCommandsResult) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.chatCommands == nil {
		b.chatCommands = make(map[string]remote.ChatCommandsResult)
	}
	b.chatCommands[chatID] = result
}

// commandRefreshCalls copies the chat ids RefreshChatCommands received.
func (b *remoteHostTestBackend) commandRefreshCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.commandRefreshes...)
}

// commandSnapshots copies the chat ids ChatCommandsSnapshot read, so a test
// can prove that a settled error or a push caused no further round trip.
func (b *remoteHostTestBackend) commandSnapshots() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.commandReads...)
}

// SetChatModel records the live model choice the client sent.
func (b *remoteHostTestBackend) SetChatModel(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.models = append(b.models, value)
	return nil
}

// SetChatEffort records the live reasoning-effort choice the client sent.
func (b *remoteHostTestBackend) SetChatEffort(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.efforts = append(b.efforts, value)
	return nil
}

// SetChatPermission records the live permission-mode choice the client sent.
func (b *remoteHostTestBackend) SetChatPermission(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.permissions = append(b.permissions, value)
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
		engine = localsync.New(newLocalSyncStore(b.svc, true), b.svc.WorkspaceID(), b.svc.DeviceID())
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
	if cfg.initialBackoff == 0 {
		cfg.initialBackoff = 10 * time.Millisecond
	}
	if cfg.maxBackoff == 0 {
		cfg.maxBackoff = 80 * time.Millisecond
	}
	if cfg.reconcileEvery == 0 {
		cfg.reconcileEvery = 100 * time.Millisecond
	}
	if cfg.triggerDelay == 0 {
		cfg.triggerDelay = 5 * time.Millisecond
	}
	if cfg.notice == nil && notices != nil {
		cfg.notice = notices.add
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

// TestRemoteSyncConvergesWorkspaceAndChat is the client session's end-to-end
// contract: a desktop client dials a real remote.Server over QUIC, syncs the
// workspace and one chat in both directions, and reports connected state.
func TestRemoteSyncConvergesWorkspaceAndChat(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	const projectID = "1a2b3c4d"
	const chatID = "9f8e7d6c"
	writeLocalProjects(t, hostSvc, []Project{{
		ID: projectID, Name: "jijm", Path: "/tmp/jijm", Created: 1762764000,
	}})
	writeLocalChats(t, hostSvc, []Chat{{
		ID: chatID, Title: "shared", ProjectID: projectID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	appendChatText(t, hostSvc, chatID, "1111111111111111", ChatAssistant, "host reply")

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	// The client names the chat offline and queues a message. Its workspace
	// has no project row; the sync must bring the host's. The chat already
	// belongs to the host, so the offline row carries that binding: host_id
	// is last-writer-wins, and an unbound local row would win the rebind and
	// take the document out of the host's sync scope.
	writeLocalChats(t, clientSvc, []Chat{{
		ID: chatID, Title: "renamed on client", ProjectID: projectID,
		HostID:  hostSvc.DeviceID(),
		Created: 1762764001, Updated: 1762764002000,
	}})
	appendChatText(t, clientSvc, chatID, "2222222222222222", ChatUser, "offline ping")

	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatal(err)
	}
	srv, backend, certPEM := startRemoteHostTestServer(t, hostSvc, device)
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	notices := &noticeCollector{}
	mgr := newRemoteHostTestManager(t, clientSvc, notices, remoteHostManagerConfig{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(mgr.stop)
	if _, err := mgr.addHost(uri); err != nil {
		t.Fatalf("addHost: %v", err)
	}

	waitForRemoteHost(t, "both documents to converge", func() bool {
		return chatHasText(t, hostSvc, chatID, "offline ping") &&
			chatHasText(t, clientSvc, chatID, "host reply") &&
			len(clientSvc.ProjectList()) == 1
	})

	// Workspace rows converged. The client's later rename wins the LWW field.
	for _, svc := range []*localDocsService{hostSvc, clientSvc} {
		chats := svc.ChatList()
		if len(chats) != 1 || chats[0].Title != "renamed on client" || chats[0].ProjectID != projectID {
			t.Fatalf("chats on %s = %+v, want the converged rename", svc.DeviceID(), chats)
		}
		projects := normalizedSyncProjects(svc.ProjectList())
		if len(projects) != 1 || projects[0].Name != "jijm" {
			t.Fatalf("projects on %s = %+v", svc.DeviceID(), projects)
		}
	}
	for _, svc := range []*localDocsService{hostSvc, clientSvc} {
		want := map[string]int{"host reply": 1, "offline ping": 1}
		if got := chatTextCounts(t, svc, chatID); len(got) != len(want) {
			t.Fatalf("chat texts on %s = %v, want %v", svc.DeviceID(), got, want)
		}
	}

	if backend.syncCalls() == 0 {
		t.Fatal("the host never received a sync call")
	}
	waitForRemoteHost(t, "the first session to finish", func() bool {
		return !mgr.states()[0].LastSync.IsZero()
	})
	state := mgr.states()[0]
	if !state.Connected {
		t.Fatalf("host state = %+v, want connected", state)
	}
	if state.LastError != "" {
		t.Fatalf("host last error = %q, want none", state.LastError)
	}
	if state.LastSync.IsZero() || state.LastSeen.IsZero() {
		t.Fatalf("host state = %+v, want sync and seen times", state)
	}
	if state.DocsExchanged < 2 {
		t.Fatalf("docs exchanged = %d, want the workspace and the chat", state.DocsExchanged)
	}
	if got := notices.snapshot(); len(got) != 0 {
		t.Fatalf("unexpected notices: %v", got)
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

// TestRemoteSyncWorkspaceMismatchNoticesOnce covers both mismatch shapes: a
// non-empty local workspace that differs from the pairing (an empty one adopts
// the host instead), and a host that answers workspace_mismatch. Neither syncs,
// and the person sees one notice.
func TestRemoteSyncWorkspaceMismatchNoticesOnce(t *testing.T) {
	t.Run("local workspace differs", func(t *testing.T) {
		hostSvc := mustOpenLocalDocs(t, t.TempDir())
		appendChatText(t, hostSvc, "9f8e7d6c", "1111111111111111", ChatAssistant, "host only")
		writeLocalChats(t, hostSvc, []Chat{{ID: "9f8e7d6c", Title: "host chat"}})

		clientSvc := mustOpenLocalDocs(t, t.TempDir()) // its own workspace
		writeLocalChats(t, clientSvc, []Chat{{ID: "7e7e7e7e", Title: "client chat"}})
		device, err := remote.NewDevice("Mac client")
		if err != nil {
			t.Fatal(err)
		}
		srv, backend, certPEM := startRemoteHostTestServer(t, hostSvc, device)
		uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

		notices := &noticeCollector{}
		mgr := newRemoteHostTestManager(t, clientSvc, notices, remoteHostManagerConfig{})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := mgr.start(ctx); err != nil {
			t.Fatalf("start: %v", err)
		}
		t.Cleanup(mgr.stop)
		if _, err := mgr.addHost(uri); err != nil {
			t.Fatalf("addHost: %v", err)
		}

		waitForRemoteHost(t, "the mismatch notice", func() bool {
			return len(notices.snapshot()) > 0
		})
		// Several reconcile periods must not repeat the notice or dial.
		time.Sleep(300 * time.Millisecond)
		if got := notices.snapshot(); len(got) != 1 {
			t.Fatalf("notices = %v, want exactly one", got)
		}
		if got := backend.syncCalls(); got != 0 {
			t.Fatalf("host got %d sync calls, want none", got)
		}
		if got := chatTextCounts(t, hostSvc, "9f8e7d6c"); len(got) != 1 {
			t.Fatalf("host chat gained rows: %v", got)
		}
		if got := clientSvc.ChatList(); len(got) != 1 || got[0].ID != "7e7e7e7e" {
			t.Fatalf("client workspace chats = %+v, want only its own", got)
		}
		if state := mgr.states()[0]; state.Connected {
			t.Fatalf("mismatched host reports connected: %+v", state)
		}
	})

	t.Run("host answers workspace_mismatch", func(t *testing.T) {
		hostSvc := mustOpenLocalDocs(t, t.TempDir())
		appendChatText(t, hostSvc, "9f8e7d6c", "1111111111111111", ChatAssistant, "host only")
		writeLocalChats(t, hostSvc, []Chat{{ID: "9f8e7d6c", Title: "host chat"}})

		clientSvc := mustOpenLocalDocs(t, t.TempDir()) // its own workspace
		appendChatText(t, clientSvc, "9f8e7d6c", "2222222222222222", ChatUser, "client only")
		writeLocalChats(t, clientSvc, []Chat{{ID: "9f8e7d6c", Title: "client chat"}})

		device, err := remote.NewDevice("Mac client")
		if err != nil {
			t.Fatal(err)
		}
		// The record claims the client's workspace, but the host belongs to
		// another one: the local pre-check passes and the server itself must
		// answer workspace_mismatch.
		srv, _, certPEM := startRemoteHostTestServer(t, hostSvc, device)
		uri := remoteHostURIParts(t, srv, certPEM, clientSvc.WorkspaceID(), hostSvc.DeviceID(), device)

		notices := &noticeCollector{}
		mgr := newRemoteHostTestManager(t, clientSvc, notices, remoteHostManagerConfig{
			initialBackoff: 10 * time.Millisecond,
			maxBackoff:     30 * time.Millisecond,
			reconcileEvery: 50 * time.Millisecond,
			triggerDelay:   5 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := mgr.start(ctx); err != nil {
			t.Fatalf("start: %v", err)
		}
		t.Cleanup(mgr.stop)
		if _, err := mgr.addHost(uri); err != nil {
			t.Fatalf("addHost: %v", err)
		}

		waitForRemoteHost(t, "the host's mismatch notice", func() bool {
			return len(notices.snapshot()) > 0
		})
		time.Sleep(300 * time.Millisecond)
		if got := notices.snapshot(); len(got) != 1 {
			t.Fatalf("notices = %v, want exactly one", got)
		}
		// No document moved in either direction.
		if got := chatTextCounts(t, clientSvc, "9f8e7d6c"); len(got) != 1 {
			t.Fatalf("client chat gained rows: %v", got)
		}
		if got := chatTextCounts(t, hostSvc, "9f8e7d6c"); len(got) != 1 {
			t.Fatalf("host chat gained rows: %v", got)
		}
	})
}

// TestRemoteSyncRetriesDialWithBackoff holds the host offline for two dial
// attempts, then brings it up; the worker must retry with growing delays and
// connect without another trigger.
func TestRemoteSyncRetriesDialWithBackoff(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	const projectID = "1a2b3c4d"
	writeLocalProjects(t, hostSvc, []Project{{ID: projectID, Name: "remote", Path: "/remote", Created: 1762764000}})

	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	fingerprint, err := remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	// Reserve a loopback port, then release it so nothing answers until the
	// server is started on it.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()

	srv := remote.New(remote.Config{
		Addr:        net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		Port:        port,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: hostSvc.WorkspaceID(),
		HostID:      hostSvc.DeviceID(),
		HostKind:    "macos",
	}, newRemoteHostTestBackend(hostSvc), func(fn func()) { fn() })
	var started atomic.Bool
	t.Cleanup(func() {
		if started.Load() {
			srv.Stop()
		}
	})

	var dialMu sync.Mutex
	var attempts []time.Time
	dial := func(ctx context.Context, cfg remote.ClientConfig) (*remote.Client, error) {
		dialMu.Lock()
		attempts = append(attempts, time.Now())
		n := len(attempts)
		dialMu.Unlock()
		if n == 3 {
			// The host comes up between the second failure and this attempt.
			if err := srv.Start(); err != nil {
				return nil, err
			}
			started.Store(true)
		}
		return remote.Dial(ctx, cfg)
	}

	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("registry load: %v", err)
	}
	rec := testRemoteHostRecord("0123456789abcdef", "slow host")
	rec.Kind = "macos"
	rec.WorkspaceID = hostSvc.WorkspaceID()
	rec.DeviceID = device.ID
	rec.CertFingerprint = fingerprint
	rec.PSK = base64.RawURLEncoding.EncodeToString(device.PSK)
	rec.Addrs = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	if err := reg.upsert(rec); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	notices := &noticeCollector{}
	mgr := newRemoteHostManager(reg, clientSvc, remoteHostManagerConfig{
		dial:           dial,
		initialBackoff: 40 * time.Millisecond,
		maxBackoff:     80 * time.Millisecond,
		reconcileEvery: time.Second,
		triggerDelay:   5 * time.Millisecond,
		dialTimeout:    100 * time.Millisecond,
		notice:         notices.add,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(mgr.stop)

	deadline := time.Now().Add(10 * time.Second)
	for len(clientSvc.ProjectList()) != 1 {
		if time.Now().After(deadline) {
			dialMu.Lock()
			n := len(attempts)
			dialMu.Unlock()
			t.Fatalf("client did not pull the project; attempts=%d state=%+v", n, mgr.states()[0])
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The project arrives mid-session; wait for the session itself so the
	// state assertions below see the completed counts, not a snapshot taken
	// while the first sync is still applying documents.
	waitForRemoteHost(t, "the host to report a completed session", func() bool {
		return !mgr.states()[0].LastSync.IsZero()
	})
	if state := mgr.states()[0]; !state.Connected {
		t.Fatalf("state = %+v, want connected after the successful session", state)
	}

	dialMu.Lock()
	got := append([]time.Time(nil), attempts...)
	dialMu.Unlock()
	if len(got) < 3 {
		t.Fatalf("dial attempts = %d, want at least 3", len(got))
	}
	if gap := got[1].Sub(got[0]); gap < 25*time.Millisecond {
		t.Fatalf("first retry after %v, want about the 40ms initial backoff", gap)
	}
	if gap := got[2].Sub(got[1]); gap < 50*time.Millisecond {
		t.Fatalf("second retry after %v, want about the 80ms doubled backoff", gap)
	}
	if state := mgr.states()[0]; state.LastError != "" {
		t.Fatalf("state = %+v, want the error cleared after connecting", state)
	} else if state.DocsExchanged < 1 || state.LastSync.IsZero() {
		t.Fatalf("state = %+v, want a completed session", state)
	}
	if got := notices.snapshot(); len(got) != 0 {
		t.Fatalf("unexpected notices: %v", got)
	}
}

// TestRemoteSyncChunksLargeMessages covers the outbound half of the chunk
// rule: a push too large for one encrypted frame leaves as sync.chunk frames
// and reassembles into the same message.
func TestRemoteSyncChunksLargeMessages(t *testing.T) {
	big := strings.Repeat("x", localsync.MaxChunkSize)
	op, err := doc.NewOp("chat-9f8e7d6c", "device", 1, doc.HLC{MS: 1}, "item.text", map[string]any{
		"id": "1111111111111111", "device": "device", "seq": 1, "text": big,
	})
	if err != nil {
		t.Fatalf("NewOp: %v", err)
	}
	msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{
		Doc: "chat-9f8e7d6c", Ops: []doc.Op{op},
	})
	if err != nil {
		t.Fatalf("NewMessage: %v", err)
	}
	chunked, err := chunkRemoteSyncMessages([]localsync.Message{msg})
	if err != nil {
		t.Fatalf("chunkRemoteSyncMessages: %v", err)
	}
	if len(chunked) < 2 {
		t.Fatalf("large push produced %d frames, want chunks", len(chunked))
	}
	var reassembler localsync.Reassembler
	var payload []byte
	for i, frame := range chunked {
		if frame.Type != localsync.TypeChunk {
			t.Fatalf("frame %d type = %s, want sync.chunk", i, frame.Type)
		}
		var chunk localsync.Chunk
		if err := frame.Decode(&chunk); err != nil {
			t.Fatalf("decode chunk %d: %v", i, err)
		}
		next, complete, err := reassembler.Add(chunk)
		if err != nil {
			t.Fatalf("reassemble chunk %d: %v", i, err)
		}
		if complete {
			payload = next
		}
	}
	if payload == nil {
		t.Fatal("chunks did not reassemble")
	}
	var got localsync.Message
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode reassembled message: %v", err)
	}
	if got.Type != localsync.TypePush {
		t.Fatalf("reassembled type = %s, want sync.push", got.Type)
	}
	var push localsync.Push
	if err := got.Decode(&push); err != nil {
		t.Fatalf("decode push: %v", err)
	}
	if push.Doc != "chat-9f8e7d6c" || len(push.Ops) != 1 {
		t.Fatalf("reassembled push = %+v", push)
	}

	// A small message is sent as itself.
	small, err := localsync.NewMessage(localsync.TypeHello, localsync.Hello{
		Schema: doc.Schema, WorkspaceID: "8f3a1c2d4e5f6071", DeviceID: "dev",
	})
	if err != nil {
		t.Fatalf("NewMessage small: %v", err)
	}
	out, err := chunkRemoteSyncMessages([]localsync.Message{small})
	if err != nil {
		t.Fatalf("chunk small: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypeHello {
		t.Fatalf("small message became %v", out)
	}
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

// TestClientSyncStoreAnnouncesOnlyBoundChats is the client-side scope contract
// (spec 5, 8.4): a store syncing one host announces the workspace and only the
// live chats whose workspace row binds them to that host. Local chats (the
// local device id, or an empty legacy row) and chats bound to another host
// stay off the connection.
func TestClientSyncStoreAnnouncesOnlyBoundChats(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	const (
		targetHost = "1111111111111111"
		otherHost  = "2222222222222222"
	)
	// A row written locally carries the local device id as its host.
	writeLocalChats(t, svc, []Chat{{ID: "7d6c5b4a", Title: "local"}})
	seedChatBoundToHost(t, svc, "aaaaaaaaaaaaaaaa", targetHost, "1a2b3c4d", "9f8e7d6c")
	seedChatBoundToHost(t, svc, "bbbbbbbbbbbbbbbb", otherHost, "2b3c4d5e", "8e7d6c5b")
	// A legacy row with no host field at all is local too.
	if err := svc.SyncApply(syncWorkspaceDoc, []doc.Op{
		mustWorkspaceOpForTest(t, "cccccccccccccccc", 1, "chat.upsert", map[string]any{
			"id": "6c5b4a3f", "title": "legacy unbound",
			"created_at": int64(1762764002000), "updated_at": int64(1762764002000),
		}),
	}); err != nil {
		t.Fatalf("seed unbound chat: %v", err)
	}

	store := newClientSyncStore(svc, nil, targetHost)
	docs, err := store.Docs()
	if err != nil {
		t.Fatalf("Docs: %v", err)
	}
	if got, want := strings.Join(docs, ","), syncWorkspaceDoc+",chat-9f8e7d6c"; got != want {
		t.Fatalf("docs = %v, want [%s]", docs, want)
	}
}

// TestClientSyncStoreKeepsBoundChatAfterWorkspaceSync covers the return path:
// when the bound chat row itself arrived from the remote host, the client
// still announces it, so the document syncs back instead of being dropped as
// foreign.
func TestClientSyncStoreKeepsBoundChatAfterWorkspaceSync(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	const targetHost = "1111111111111111"
	seedChatBoundToHost(t, svc, "aaaaaaaaaaaaaaaa", targetHost, "1a2b3c4d", "9f8e7d6c")

	store := newClientSyncStore(svc, nil, targetHost)
	docs, err := store.Docs()
	if err != nil {
		t.Fatalf("Docs: %v", err)
	}
	if got, want := strings.Join(docs, ","), syncWorkspaceDoc+",chat-9f8e7d6c"; got != want {
		t.Fatalf("docs = %v, want [%s]", docs, want)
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
		t.Fatalf("dial: %v", err)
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

// TestRemoteSyncSessionReassemblesPagedReply covers the client half of reply
// paging: the host pages two 600 KiB messages, and the session drains every
// page so the caller sees the whole logical reply.
func TestRemoteSyncSessionReassemblesPagedReply(t *testing.T) {
	first := pagedSyncMessage(t, 600<<10, "first")
	second := pagedSyncMessage(t, 600<<10, "second")
	backend := &fixedReplySyncBackend{reply: []localsync.Message{first, second}}
	srv, certPEM, device := startRemoteSyncTestServer(t, backend)
	client := dialRemoteTestClient(t, srv, certPEM, device, 3*time.Second)
	session := &remoteSyncSession{client: client}

	request, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: "chat-1"})
	if err != nil {
		t.Fatalf("build pull: %v", err)
	}
	replies, err := session.call(context.Background(), []localsync.Message{request})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if len(replies) != 2 {
		t.Fatalf("replies = %d, want both paged messages", len(replies))
	}
	if len(replies[0].Payload) != len(first.Payload) || len(replies[1].Payload) != len(second.Payload) {
		t.Fatalf("reply payloads = %d/%d bytes, want %d/%d",
			len(replies[0].Payload), len(replies[1].Payload), len(first.Payload), len(second.Payload))
	}
	if got := len(backend.received()); got != 1 {
		t.Fatalf("backend batches = %d, want the one logical batch", got)
	}
}

// TestRemoteSyncSessionPagesOversizeBatch covers the outbound half: a logical
// message whose chunk frames together exceed one encrypted frame leaves as
// several sync requests, reaches the backend whole, and the reply returns
// intact.
func TestRemoteSyncSessionPagesOversizeBatch(t *testing.T) {
	ack, err := localsync.NewMessage(localsync.TypeAck, localsync.Ack{Doc: "chat-big"})
	if err != nil {
		t.Fatalf("build ack: %v", err)
	}
	backend := &chunkAckSyncBackend{reply: []localsync.Message{ack}}
	srv, certPEM, device := startRemoteSyncTestServer(t, backend)
	client := dialRemoteTestClient(t, srv, certPEM, device, 10*time.Second)
	session := &remoteSyncSession{client: client}

	big := pagedSyncMessage(t, 1200<<10, "big")
	replies, err := session.call(context.Background(), []localsync.Message{big})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if len(replies) != 1 || replies[0].Type != localsync.TypeAck {
		t.Fatalf("replies = %+v, want the host's ack", replies)
	}

	batches, payload, complete := backend.result()
	if batches < 2 {
		t.Fatalf("backend batches = %d, want the oversize batch paged", batches)
	}
	if !complete {
		t.Fatal("the backend never received the complete logical message")
	}
	var got localsync.Message
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode reassembled message: %v", err)
	}
	if got.Type != big.Type || string(got.Payload) != string(big.Payload) {
		t.Fatalf("reassembled %s (%d bytes), want %s (%d bytes)",
			got.Type, len(got.Payload), big.Type, len(big.Payload))
	}
}

// TestRemoteSyncPagesThreeMiBSnapshot is the end-to-end paging contract: a
// chat snapshot far larger than one frame round-trips through a real
// remote.Server and remote.Client over loopback, and the client applies it.
func TestRemoteSyncPagesThreeMiBSnapshot(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	const chatID = "9f8e7d6c"
	writeLocalChats(t, hostSvc, []Chat{{
		ID: chatID, Title: "big", Created: 1762764001, Updated: 1762764001000,
	}})
	bigText := strings.Repeat("x", 3<<20)
	appendChatText(t, hostSvc, chatID, "1111111111111111", ChatAssistant, bigText)

	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatal(err)
	}
	srv, _, certPEM := startRemoteHostTestServer(t, hostSvc, device)

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	client := dialRemoteTestClient(t, srv, certPEM, device, 10*time.Second)
	store := newClientSyncStore(clientSvc, nil, hostSvc.DeviceID())
	engine := localsync.New(store, clientSvc.WorkspaceID(), clientSvc.DeviceID())
	session := newRemoteSyncSession(nil, client, engine, store)

	docs, err := session.run(context.Background())
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if docs == 0 {
		t.Fatal("the session processed no documents")
	}
	if !chatHasText(t, clientSvc, chatID, bigText) {
		t.Fatal("the client did not apply the 3 MiB snapshot")
	}
}

// TestRemoteSyncSessionAnnouncesOnlyBoundChats drives a real client engine's
// hello: the announcement a remote host receives carries the workspace and the
// chats bound to that host, never a local or another host's chat document.
func TestRemoteSyncSessionAnnouncesOnlyBoundChats(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	const (
		targetHost = "1111111111111111"
		otherHost  = "2222222222222222"
	)
	writeLocalChats(t, svc, []Chat{{ID: "7d6c5b4a", Title: "local"}})
	seedChatBoundToHost(t, svc, "aaaaaaaaaaaaaaaa", targetHost, "1a2b3c4d", "9f8e7d6c")
	seedChatBoundToHost(t, svc, "bbbbbbbbbbbbbbbb", otherHost, "2b3c4d5e", "8e7d6c5b")

	store := newClientSyncStore(svc, nil, targetHost)
	engine := localsync.New(store, svc.WorkspaceID(), svc.DeviceID())
	msg, err := engine.HelloMessage()
	if err != nil {
		t.Fatalf("HelloMessage: %v", err)
	}
	var hello localsync.Hello
	if err := msg.Decode(&hello); err != nil {
		t.Fatalf("decode hello: %v", err)
	}
	for _, want := range []string{syncWorkspaceDoc, "chat-9f8e7d6c"} {
		if _, ok := hello.Docs[want]; !ok {
			t.Fatalf("hello docs = %v, want %s", hello.Docs, want)
		}
	}
	if len(hello.Docs) != 2 {
		t.Fatalf("hello docs = %v, want only the workspace and the bound chat", hello.Docs)
	}
}

// TestPairingURIUsesAdoptedWorkspaceID covers a host that joined a peer's
// workspace after its listener cached the original id at startup: a link
// generated now must name the adopted workspace, or the phone would be sent
// to the wrong document set.
func TestPairingURIUsesAdoptedWorkspaceID(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	originalID := svc.WorkspaceID()
	const adoptedID = "fedcba9876543210"
	if err := svc.AdoptWorkspace(adoptedID); err != nil {
		t.Fatalf("AdoptWorkspace: %v", err)
	}

	a := New("")
	a.localDocs = svc
	device, err := remote.NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	srv := remote.New(remote.Config{
		Port:    remote.DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []remote.Device{device},
		// What the listener cached when it started, before the adoption.
		WorkspaceID: originalID,
		HostID:      svc.DeviceID(),
		HostKind:    "macos",
	}, a, func(fn func()) { fn() })

	uri, err := srv.PairingURI(device.ID, device.Name, []string{"192.168.1.10"})
	if err != nil {
		t.Fatalf("PairingURI: %v", err)
	}
	pairing, err := remote.ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse pairing uri: %v", err)
	}
	if pairing.WorkspaceID != adoptedID {
		t.Fatalf("link workspace = %q, want the adopted %q", pairing.WorkspaceID, adoptedID)
	}
}
