package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"jijm/internal/git"
	"jijm/internal/remote"
)

// remotePanelProjectID is the host project every remote panel test reads.
// The chat names it and the fake host serves it; no local path is involved.
const remotePanelProjectID = "1a2b3c4d"

// remotePanelRunKeys is one terminal.keys request a fake host received.
type remotePanelRunKeys struct {
	RunID string
	Keys  []string
}

// remotePanelShellInput is one shell.input request a fake host received.
type remotePanelShellInput struct {
	Text  string
	Enter bool
}

// remotePanelGitStatusCall is one git.status request a fake host received.
type remotePanelGitStatusCall struct {
	ProjectID string
}

// remotePanelGitDiffCall is one git.diff request a fake host received.
type remotePanelGitDiffCall struct {
	ProjectID string
	Entry     remote.GitEntry
}

// remotePanelFilesListCall is one files.list request a fake host received.
type remotePanelFilesListCall struct {
	ProjectID string
	Dir       string
}

// remotePanelFilesReadCall is one files.read request a fake host received.
type remotePanelFilesReadCall struct {
	ProjectID string
	Path      string
}

// remotePanelTestBackend embeds the live-chat test backend and adds the run
// terminal, personal shell, Git and Files projections a remote panel reads.
// It records every request so a test can assert the wire contract.
type remotePanelTestBackend struct {
	*remoteHostTestBackend

	runs      []remote.RunSummary
	terminals map[string]remote.TerminalText
	requested []string
	runKeys   []remotePanelRunKeys
	shell     remote.ShellTextResult
	starts    int
	restarts  int
	inputs    []remotePanelShellInput
	shellKeys [][]string

	gitStatus     remote.GitStatusResult
	gitStatusGate chan struct{}
	gitDiffs      map[string]remote.GitFileDiffResult
	statusCalls   []remotePanelGitStatusCall
	diffCalls     []remotePanelGitDiffCall

	filesLists map[string]remote.FilesListResult
	filesReads map[string]remote.FilesReadResult
	listCalls  []remotePanelFilesListCall
	readCalls  []remotePanelFilesReadCall
}

func newRemotePanelTestBackend(svc *localDocsService) *remotePanelTestBackend {
	return &remotePanelTestBackend{
		remoteHostTestBackend: newRemoteHostTestBackend(svc),
		terminals:             make(map[string]remote.TerminalText),
		gitDiffs:              make(map[string]remote.GitFileDiffResult),
		filesLists:            make(map[string]remote.FilesListResult),
		filesReads:            make(map[string]remote.FilesReadResult),
	}
}

// setRun installs one run and its terminal projection.
func (b *remotePanelTestBackend) setRun(run remote.RunSummary, text remote.TerminalText) {
	b.mu.Lock()
	b.runs = []remote.RunSummary{run}
	b.terminals[run.ID] = text
	b.mu.Unlock()
}

// setTerminalText changes one run's terminal text for the next Publish.
func (b *remotePanelTestBackend) setTerminalText(runID, text string) {
	b.mu.Lock()
	projection := b.terminals[runID]
	projection.Text = text
	b.terminals[runID] = projection
	b.mu.Unlock()
}

func (b *remotePanelTestBackend) Snapshot() remote.Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return remote.Snapshot{Runs: append([]remote.RunSummary(nil), b.runs...)}
}

func (b *remotePanelTestBackend) Terminal(runID string) (remote.TerminalText, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text, ok := b.terminals[runID]
	return text, ok
}

func (b *remotePanelTestBackend) RequestTerminal(runID string) {
	b.mu.Lock()
	b.requested = append(b.requested, runID)
	b.mu.Unlock()
}

func (b *remotePanelTestBackend) SendRunKeys(runID string, keys []string) error {
	b.mu.Lock()
	b.runKeys = append(b.runKeys, remotePanelRunKeys{RunID: runID, Keys: append([]string(nil), keys...)})
	b.mu.Unlock()
	return nil
}

func (b *remotePanelTestBackend) setShell(shell remote.ShellTextResult) {
	b.mu.Lock()
	b.shell = shell
	b.mu.Unlock()
}

func (b *remotePanelTestBackend) setShellText(text string) {
	b.mu.Lock()
	b.shell.Text = text
	b.mu.Unlock()
}

func (b *remotePanelTestBackend) ShellState() remote.ShellStatusResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shell.ShellStatusResult
}

func (b *remotePanelTestBackend) ShellText() remote.ShellTextResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shell
}

func (b *remotePanelTestBackend) ShellStart() error {
	b.mu.Lock()
	b.starts++
	if b.shell.State == "none" || b.shell.State == "exited" {
		b.shell.State, b.shell.Status, b.shell.Running = "starting", "连接中", false
	}
	b.mu.Unlock()
	return nil
}

func (b *remotePanelTestBackend) ShellRestart() error {
	b.mu.Lock()
	b.restarts++
	b.shell.State, b.shell.Status, b.shell.Running = "starting", "连接中", false
	b.mu.Unlock()
	return nil
}

func (b *remotePanelTestBackend) ShellInput(text string, enter bool) error {
	b.mu.Lock()
	b.inputs = append(b.inputs, remotePanelShellInput{Text: text, Enter: enter})
	b.mu.Unlock()
	return nil
}

func (b *remotePanelTestBackend) ShellKeys(keys []string) error {
	b.mu.Lock()
	b.shellKeys = append(b.shellKeys, append([]string(nil), keys...))
	b.mu.Unlock()
	return nil
}

func (b *remotePanelTestBackend) setGitStatus(status remote.GitStatusResult) {
	b.mu.Lock()
	b.gitStatus = status
	b.mu.Unlock()
}

// holdGitStatus makes the next git.status block until the returned release
// runs, so a test can race a reply against a chat switch.
func (b *remotePanelTestBackend) holdGitStatus() (release func()) {
	b.mu.Lock()
	gate := make(chan struct{})
	b.gitStatusGate = gate
	b.mu.Unlock()
	return func() { close(gate) }
}

func (b *remotePanelTestBackend) setGitDiff(path string, diff remote.GitFileDiffResult) {
	b.mu.Lock()
	b.gitDiffs[path] = diff
	b.mu.Unlock()
}

func (b *remotePanelTestBackend) GitStatus(projectID string) (remote.GitStatusResult, error) {
	b.mu.Lock()
	b.statusCalls = append(b.statusCalls, remotePanelGitStatusCall{ProjectID: projectID})
	status, gate := b.gitStatus, b.gitStatusGate
	b.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return status, nil
}

func (b *remotePanelTestBackend) GitDiff(projectID string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	b.mu.Lock()
	b.diffCalls = append(b.diffCalls, remotePanelGitDiffCall{ProjectID: projectID, Entry: entry})
	diff := b.gitDiffs[entry.Path]
	b.mu.Unlock()
	return diff, nil
}

func (b *remotePanelTestBackend) setFilesList(dir string, result remote.FilesListResult) {
	b.mu.Lock()
	b.filesLists[dir] = result
	b.mu.Unlock()
}

func (b *remotePanelTestBackend) setFilesRead(path string, result remote.FilesReadResult) {
	b.mu.Lock()
	b.filesReads[path] = result
	b.mu.Unlock()
}

func (b *remotePanelTestBackend) FilesList(projectID, dir string) (remote.FilesListResult, error) {
	b.mu.Lock()
	b.listCalls = append(b.listCalls, remotePanelFilesListCall{ProjectID: projectID, Dir: dir})
	result := b.filesLists[dir]
	b.mu.Unlock()
	return result, nil
}

func (b *remotePanelTestBackend) FilesRead(projectID, path string) (remote.FilesReadResult, error) {
	b.mu.Lock()
	b.readCalls = append(b.readCalls, remotePanelFilesReadCall{ProjectID: projectID, Path: path})
	result := b.filesReads[path]
	b.mu.Unlock()
	return result, nil
}

func (b *remotePanelTestBackend) watchedRuns() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.requested...)
}

func (b *remotePanelTestBackend) keyCalls() []remotePanelRunKeys {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]remotePanelRunKeys, len(b.runKeys))
	for i, call := range b.runKeys {
		out[i] = remotePanelRunKeys{RunID: call.RunID, Keys: append([]string(nil), call.Keys...)}
	}
	return out
}

func (b *remotePanelTestBackend) shellInputs() []remotePanelShellInput {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remotePanelShellInput(nil), b.inputs...)
}

func (b *remotePanelTestBackend) shellKeyCalls() [][]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([][]string, len(b.shellKeys))
	for i, keys := range b.shellKeys {
		out[i] = append([]string(nil), keys...)
	}
	return out
}

func (b *remotePanelTestBackend) shellStartCount() (starts, restarts int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts, b.restarts
}

func (b *remotePanelTestBackend) statusRequests() []remotePanelGitStatusCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remotePanelGitStatusCall(nil), b.statusCalls...)
}

func (b *remotePanelTestBackend) diffRequests() []remotePanelGitDiffCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remotePanelGitDiffCall(nil), b.diffCalls...)
}

func (b *remotePanelTestBackend) listRequests() []remotePanelFilesListCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remotePanelFilesListCall(nil), b.listCalls...)
}

func (b *remotePanelTestBackend) readRequests() []remotePanelFilesReadCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remotePanelFilesReadCall(nil), b.readCalls...)
}

// remotePanelBlockingCaller stands in for the link's Call. It records every
// method and holds calls to one method until release, so a test can stop a
// panel while its watch reply is still in flight.
type remotePanelBlockingCaller struct {
	mu      sync.Mutex
	methods []string
	block   string
	started chan string
	release chan struct{}
}

func newRemotePanelBlockingCaller(block string) *remotePanelBlockingCaller {
	return &remotePanelBlockingCaller{
		block: block, started: make(chan string, 32), release: make(chan struct{}),
	}
}

func (c *remotePanelBlockingCaller) call(method string, params, result any) error {
	c.mu.Lock()
	c.methods = append(c.methods, method)
	c.mu.Unlock()
	if method == c.block {
		select {
		case c.started <- method:
		default:
		}
		<-c.release
	}
	return nil
}

func (c *remotePanelBlockingCaller) waitStarted(t *testing.T, method string) {
	t.Helper()
	select {
	case got := <-c.started:
		if got != method {
			t.Fatalf("the panel sent %q, want the blocking %q", got, method)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the panel never sent %q", method)
	}
}

func (c *remotePanelBlockingCaller) sent(method string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, got := range c.methods {
		if got == method {
			return true
		}
	}
	return false
}

// remotePanelTestFixture is the desktop client of the remote-panel tests: a
// loopback host whose projections the fake backend serves, a pairing record,
// and an active chat bound to that host.
type remotePanelTestFixture struct {
	t         *testing.T
	app       *App
	ui        *testUILoop
	manager   *remoteHostManager
	server    *remote.Server
	backend   *remotePanelTestBackend
	hostSvc   *localDocsService
	clientSvc *localDocsService
	chatID    string
	hostID    string
	cancel    context.CancelFunc
}

func newRemotePanelTestFixture(t *testing.T, addr ...string) *remotePanelTestFixture {
	t.Helper()
	listenAddr := "127.0.0.1:0"
	if len(addr) > 0 && addr[0] != "" {
		listenAddr = addr[0]
	}
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	backend := newRemotePanelTestBackend(hostSvc)
	srv := remote.New(remote.Config{
		Addr:        listenAddr,
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: hostSvc.WorkspaceID(),
		HostID:      hostSvc.DeviceID(),
		HostKind:    "macos",
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		reconcileEvery: time.Hour,
		dialTimeout:    250 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		mgr.stop()
		t.Fatalf("addHost: %v", err)
	}

	const chatID = "abcdef21"
	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{
		ID: chatID, Title: "remote", ProjectID: remotePanelProjectID,
		HostID: hostSvc.DeviceID(), Host: "studio",
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items

	f := &remotePanelTestFixture{
		t: t, app: a, ui: loop, manager: mgr, server: srv, backend: backend,
		hostSvc: hostSvc, clientSvc: clientSvc, chatID: chatID,
		hostID: hostSvc.DeviceID(), cancel: cancel,
	}
	t.Cleanup(func() {
		f.ui.do(t, func() { a.stopRemoteChatLinks() })
		cancel()
		mgr.stop()
		loop.stop()
	})
	return f
}

// online opens the live link for the fixture's chat and waits for it. With
// no snapshot the host serves an empty chat.
func (f *remotePanelTestFixture) online(snapshot ...remote.ChatSnapshot) *remoteChatLink {
	f.t.Helper()
	chat := remote.ChatSnapshot{}
	if len(snapshot) > 0 {
		chat = snapshot[0]
	}
	f.backend.setChatSnapshot(chat)
	f.ui.do(f.t, func() { f.app.syncRemoteChatLink() })
	return f.waitOnline()
}

func (f *remotePanelTestFixture) waitOnline() *remoteChatLink {
	f.t.Helper()
	var online *remoteChatLink
	waitFor(f.t, "the remote chat link to come online", 10*time.Second, func() bool {
		var l *remoteChatLink
		var state remoteChatState
		f.ui.do(f.t, func() {
			l = f.app.remoteChatLink()
			if l != nil {
				state = l.State()
			}
		})
		if l != nil && state == remoteChatOnline {
			online = l
			return true
		}
		return false
	})
	return online
}

// waitGit waits for the Git panel's plain data to satisfy cond.
func (f *remotePanelTestFixture) waitGit(what string, cond func(*App) bool) {
	f.t.Helper()
	waitFor(f.t, what, 10*time.Second, func() bool {
		var ok bool
		f.ui.do(f.t, func() { ok = cond(f.app) })
		return ok
	})
}

// gitData copies the Git panel's data on the UI loop.
func (f *remotePanelTestFixture) gitData() gitData {
	var data gitData
	f.ui.do(f.t, func() { data = f.app.git.data })
	return data
}

// gitDiffState copies the panel's inline diff on the UI loop.
func (f *remotePanelTestFixture) gitDiffState() (diff git.FileDiff, sections int, errText string, loading bool, selected string) {
	f.ui.do(f.t, func() {
		diff = f.app.git.diff
		sections = len(f.app.git.sections)
		errText = f.app.git.diffErr
		loading = f.app.git.diffLoading
		selected = f.app.git.selectedPath
	})
	return
}

// waitFiles waits for the Files panel's plain data to satisfy cond.
func (f *remotePanelTestFixture) waitFiles(what string, cond func(*App) bool) {
	f.t.Helper()
	waitFor(f.t, what, 10*time.Second, func() bool {
		var ok bool
		f.ui.do(f.t, func() { ok = cond(f.app) })
		return ok
	})
}

// filesData copies the Files panel's data on the UI loop.
func (f *remotePanelTestFixture) filesData() filesData {
	var data filesData
	f.ui.do(f.t, func() { data = f.app.files.data })
	return data
}

// runChatSnapshot is a chat whose newest run is runID.
func runChatSnapshot(runID, text string) remote.ChatSnapshot {
	return remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{
			{ID: "1111111111111111", Kind: "user", Text: text},
			{ID: "run:" + runID, Kind: "run", RunID: runID},
		},
	}
}
