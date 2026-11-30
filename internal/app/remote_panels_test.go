package app

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"jijm/internal/git"
	"jijm/internal/host"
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

	// shellVT is the fake host's own shell screen, which a client attaches to
	// with shell.attach. Nil until a test starts it, and nil means the host
	// cannot stream its shell.
	shellVT *remotePanelVTHost
	// shellVTRefuse makes shell.attach answer unsupported, as a host build
	// that predates the stream does.
	shellVTRefuse bool
	attachCalls   int

	// runVTs are the fake host's own screens for run terminals, keyed by run,
	// which a client attaches to with terminal.attach; nil means the host
	// cannot stream a run terminal. runAttachCalls counts each run's attaches.
	runVTs         map[string]*remotePanelVTHost
	runAttachCalls map[string]int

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
		runVTs:                make(map[string]*remotePanelVTHost),
		runAttachCalls:        make(map[string]int),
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

// refuseShellVT makes shell.attach answer unsupported, as a host build that
// predates the stream does.
func (b *remotePanelTestBackend) refuseShellVT() {
	b.mu.Lock()
	b.shellVTRefuse = true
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

func (b *remotePanelTestBackend) Host() host.Host {
	return remotePanelTestHost{b: b}
}

type remotePanelTestHost struct{ b *remotePanelTestBackend }

func (h remotePanelTestHost) ID() string { return "panel-test" }
func (h remotePanelTestHost) Caps() host.Caps {
	return host.Caps{Version: host.HostAPIVersion, Domains: host.DomainsAll}
}
func (h remotePanelTestHost) Git() host.Git                           { return remotePanelTestGit{b: h.b} }
func (h remotePanelTestHost) Files() host.Files                       { return remotePanelTestFiles{b: h.b} }
func (h remotePanelTestHost) GitHub() host.GitHub                     { return remoteGitFilesGitHub{} }
func (h remotePanelTestHost) Terminal() host.Terminal                 { return remoteGitFilesTerminal{} }
func (h remotePanelTestHost) ProjectTerminals() host.ProjectTerminals { return nil }

type remotePanelTestGit struct{ b *remotePanelTestBackend }

func (g remotePanelTestGit) CanWrite() bool { return false }
func (g remotePanelTestGit) Repos(_ context.Context, _ host.ProjectRef) (host.ReposResult, error) {
	return host.ReposResult{}, remote.ErrUnsupported
}
func (g remotePanelTestGit) Status(_ context.Context, project host.ProjectRef, _ string, limit int) (host.StatusResult, error) {
	return g.b.GitStatus(project.ProjectID, limit)
}
func (g remotePanelTestGit) Worktrees(_ context.Context, _ host.ProjectRef, _ string) (host.WorktreesResult, error) {
	return host.WorktreesResult{}, remote.ErrUnsupported
}
func (g remotePanelTestGit) Branches(_ context.Context, _ host.ProjectRef, _ string) (host.BranchesResult, error) {
	return host.BranchesResult{}, remote.ErrUnsupported
}

func (g remotePanelTestGit) Stashes(_ context.Context, _ host.ProjectRef, _ string) ([]host.Stash, error) {
	return nil, remote.ErrUnsupported
}

func (g remotePanelTestGit) LogSearch(_ context.Context, _ host.ProjectRef, _ string, _ host.LogQuery) ([]host.CommitSummary, error) {
	return nil, remote.ErrUnsupported
}
func (g remotePanelTestGit) FileDiff(_ context.Context, project host.ProjectRef, _ string, entry host.Entry, _ int) (host.FileDiffResult, error) {
	return g.b.GitDiff(project.ProjectID, entry)
}
func (g remotePanelTestGit) CommitDiff(_ context.Context, _ host.ProjectRef, _, _ string, _ int) (host.DiffResult, error) {
	return host.DiffResult{}, remote.ErrUnsupported
}
func (g remotePanelTestGit) WorktreeDiff(_ context.Context, _ host.ProjectRef, _ string, _ int) (host.FileDiffResult, error) {
	return host.FileDiffResult{}, remote.ErrUnsupported
}
func (g remotePanelTestGit) Write(_ context.Context, _ host.ProjectRef, _ string, _ host.WriteOp) (host.WriteResult, error) {
	// This fixture renders panels rather than driving writes; answering
	// success keeps its v4 hello truthful. The gitfiles fixture records what
	// actually crossed the wire.
	return host.WriteResult{}, nil
}

type remotePanelTestFiles struct{ b *remotePanelTestBackend }

func (f remotePanelTestFiles) CanWrite() bool { return false }
func (f remotePanelTestFiles) List(_ context.Context, project host.ProjectRef, dir string) (host.FilesListResult, error) {
	return f.b.FilesList(project.ProjectID, dir)
}
func (f remotePanelTestFiles) Read(_ context.Context, project host.ProjectRef, path string) (host.FilesReadResult, error) {
	return f.b.FilesRead(project.ProjectID, path)
}
func (f remotePanelTestFiles) DirList(_ context.Context, _ string) (host.DirListResult, error) {
	return host.DirListResult{}, remote.ErrUnsupported
}
func (f remotePanelTestFiles) Save(_ context.Context, _ host.ProjectRef, _, _, revision string) (host.FilesSaveResult, error) {
	return host.FilesSaveResult{Revision: revision + "-saved"}, nil
}

func (b *remotePanelTestBackend) GitStatus(projectID string, limit int) (remote.GitStatusResult, error) {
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

// remotePanelVTConn is the program side of the fake host's shell terminal. A
// test scripts the host's screen with terminal.Feed, so the conn records what
// the terminal writes and otherwise stays silent until it is closed.
type remotePanelVTConn struct {
	mu     sync.Mutex
	writes bytes.Buffer
	closed bool
	done   chan struct{}
}

func newRemotePanelVTConn() *remotePanelVTConn {
	return &remotePanelVTConn{done: make(chan struct{})}
}

func (c *remotePanelVTConn) Read([]byte) (int, error) {
	<-c.done
	return 0, io.EOF
}

func (c *remotePanelVTConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, io.ErrClosedPipe
	}
	return c.writes.Write(p)
}

func (c *remotePanelVTConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	close(c.done)
	return nil
}

// remotePanelVTHost is the fake host's own shell screen: a real mygo terminal,
// which the fixture's shell.attach mirrors exactly as the app mirrors the shell
// it draws. The frames a client receives are therefore the library's own VT
// for a screen the test wrote.
type remotePanelVTHost struct {
	mu       sync.Mutex
	term     *terminal.Terminal
	conn     *remotePanelVTConn
	mirrors  map[string]*terminal.Mirror
	raw      [][]byte
	resizes  [][2]int
	detaches []string
	// closed and exitCode are a run terminal's end: the client's screen ends
	// with these facts once the last frame has gone out. endSent makes that
	// event travel once.
	closed   bool
	exitCode *int
	endSent  bool
}

// startShellVT builds the fake host's shell screen, so a client can attach.
func (b *remotePanelTestBackend) startShellVT(t *testing.T) *remotePanelVTHost {
	t.Helper()
	conn := newRemotePanelVTConn()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatalf("host shell terminal: %v", err)
	}
	host := &remotePanelVTHost{term: term, conn: conn, mirrors: make(map[string]*terminal.Mirror)}
	t.Cleanup(func() {
		_ = term.Close()
		_ = conn.Close()
	})
	b.mu.Lock()
	b.shellVT = host
	b.mu.Unlock()
	return host
}

// startRunVT builds the fake host's own screen for one run's terminal, so a
// client can attach to it with terminal.attach. The frames a client receives
// are the library's own VT for a screen the test wrote, exactly as the shell's
// are.
func (b *remotePanelTestBackend) startRunVT(t *testing.T, runID string) *remotePanelVTHost {
	t.Helper()
	conn := newRemotePanelVTConn()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatalf("run terminal %s: %v", runID, err)
	}
	host := &remotePanelVTHost{term: term, conn: conn, mirrors: make(map[string]*terminal.Mirror)}
	t.Cleanup(func() {
		_ = term.Close()
		_ = conn.Close()
	})
	b.mu.Lock()
	b.runVTs[runID] = host
	b.mu.Unlock()
	return host
}

// runVTHost copies the fake host's screen for one run.
func (b *remotePanelTestBackend) runVTHost(runID string) *remotePanelVTHost {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.runVTs[runID]
}

// runVTFeed writes to a run's screen, as the run's program would.
func (b *remotePanelTestBackend) runVTFeed(runID, data string) {
	if host := b.runVTHost(runID); host != nil {
		host.term.Feed([]byte(data))
	}
}

// endRunVT ends a run's terminal with an optional exit code, as a finished
// program does.
func (b *remotePanelTestBackend) endRunVT(runID string, exitCode *int) {
	host := b.runVTHost(runID)
	if host == nil {
		return
	}
	host.mu.Lock()
	host.closed = true
	host.exitCode = exitCode
	host.mu.Unlock()
}

// runVTRaw returns every terminal.raw write one run's screen received.
func (b *remotePanelTestBackend) runVTRaw(runID string) [][]byte {
	host := b.runVTHost(runID)
	if host == nil {
		return nil
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	out := make([][]byte, len(host.raw))
	for i, data := range host.raw {
		out[i] = append([]byte(nil), data...)
	}
	return out
}

// runVTResizes returns every terminal.resize one run's screen received.
func (b *remotePanelTestBackend) runVTResizes(runID string) [][2]int {
	host := b.runVTHost(runID)
	if host == nil {
		return nil
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return append([][2]int(nil), host.resizes...)
}

// runVTDetaches returns every terminal.detach one run's screen received.
func (b *remotePanelTestBackend) runVTDetaches(runID string) []string {
	host := b.runVTHost(runID)
	if host == nil {
		return nil
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return append([]string(nil), host.detaches...)
}

// runVTMirrors reports how many mirrors one run's screen holds.
func (b *remotePanelTestBackend) runVTMirrors(runID string) int {
	host := b.runVTHost(runID)
	if host == nil {
		return 0
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return len(host.mirrors)
}

// runVTSize is one run's screen size as the fake host has it.
func (b *remotePanelTestBackend) runVTSize(runID string) (int, int) {
	host := b.runVTHost(runID)
	if host == nil {
		return 0, 0
	}
	return host.term.Size()
}

// runVTAttachCalls counts terminal.attach requests one run received.
func (b *remotePanelTestBackend) runVTAttachCalls(runID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.runAttachCalls[runID]
}

// RunTerminalAttach serves terminal.attach from the fake host's own screen.
func (b *remotePanelTestBackend) RunTerminalAttach(id, runID string, cols, rows int) (remote.ShellAttachResult, error) {
	b.mu.Lock()
	host := b.runVTs[runID]
	b.runAttachCalls[runID]++
	b.mu.Unlock()
	if host == nil {
		return remote.ShellAttachResult{}, remote.ErrUnsupported
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if existing := host.mirrors[id]; existing != nil {
		existing.Reset()
	} else {
		mirror, err := host.term.NewMirror()
		if err != nil {
			return remote.ShellAttachResult{}, remote.ErrUnsupported
		}
		host.mirrors[id] = mirror
	}
	if cols > 0 && rows > 0 {
		host.term.Resize(cols, rows)
	}
	c, r := host.term.Size()
	return remote.ShellAttachResult{Cols: c, Rows: r}, nil
}

// RunTerminalFrame serves terminal.frame from the fake host's own screen.
func (b *remotePanelTestBackend) RunTerminalFrame(id, runID string) (remote.ShellFrame, bool) {
	host := b.runVTHost(runID)
	if host == nil {
		return remote.ShellFrame{}, false
	}
	host.mu.Lock()
	mirror := host.mirrors[id]
	closed, exit, sent := host.closed, host.exitCode, host.endSent
	host.mu.Unlock()
	frame := remote.ShellFrame{RunID: runID, AtMS: time.Now().UnixMilli()}
	if mirror != nil {
		frame.Data, _ = mirror.Frame()
	}
	frame.Cols, frame.Rows = host.term.Size()
	if len(frame.Data) == 0 {
		if !closed || sent {
			return remote.ShellFrame{}, false
		}
		host.mu.Lock()
		host.endSent = true
		host.mu.Unlock()
		frame.Closed = true
		frame.ExitCode = exit
	}
	return frame, true
}

// RunTerminalRaw records one run's typed bytes.
func (b *remotePanelTestBackend) RunTerminalRaw(id, runID string, data []byte) error {
	host := b.runVTHost(runID)
	if host == nil {
		return remote.ErrNotReady
	}
	host.mu.Lock()
	host.raw = append(host.raw, append([]byte(nil), data...))
	host.mu.Unlock()
	return nil
}

// RunTerminalResize records and applies one run's size.
func (b *remotePanelTestBackend) RunTerminalResize(id, runID string, cols, rows int) error {
	host := b.runVTHost(runID)
	if host == nil {
		return remote.ErrNotReady
	}
	host.mu.Lock()
	host.resizes = append(host.resizes, [2]int{cols, rows})
	host.mu.Unlock()
	host.term.Resize(cols, rows)
	return nil
}

// RunTerminalDetach frees one client's mirror of a run's screen.
func (b *remotePanelTestBackend) RunTerminalDetach(id, runID string) {
	host := b.runVTHost(runID)
	if host == nil {
		return
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	host.detaches = append(host.detaches, id)
	if mirror := host.mirrors[id]; mirror != nil {
		mirror.Close()
		delete(host.mirrors, id)
	}
}

// shellVTHost copies the fake host's shell screen on the UI loop.
func (b *remotePanelTestBackend) shellVTHost() *remotePanelVTHost {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.shellVT
}

// vtFeed writes to the fake host's screen, as its shell program would.
func (b *remotePanelTestBackend) vtFeed(data string) {
	host := b.shellVTHost()
	if host == nil {
		return
	}
	host.term.Feed([]byte(data))
}

// vtRaw returns every shell.raw write the fake host received.
func (b *remotePanelTestBackend) vtRaw() [][]byte {
	host := b.shellVTHost()
	if host == nil {
		return nil
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	out := make([][]byte, len(host.raw))
	for i, data := range host.raw {
		out[i] = append([]byte(nil), data...)
	}
	return out
}

// vtResizes returns every shell.resize the fake host received.
func (b *remotePanelTestBackend) vtResizes() [][2]int {
	host := b.shellVTHost()
	if host == nil {
		return nil
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return append([][2]int(nil), host.resizes...)
}

// vtDetaches returns every shell.detach the fake host received.
func (b *remotePanelTestBackend) vtDetaches() []string {
	host := b.shellVTHost()
	if host == nil {
		return nil
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return append([]string(nil), host.detaches...)
}

// vtMirrors reports how many mirrors the fake host holds for clients.
func (b *remotePanelTestBackend) vtMirrors() int {
	host := b.shellVTHost()
	if host == nil {
		return 0
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	return len(host.mirrors)
}

// vtAttachCalls counts the shell.attach requests the fake host received.
func (b *remotePanelTestBackend) vtAttachCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.attachCalls
}

func (b *remotePanelTestBackend) ShellAttach(id string, cols, rows int) (remote.ShellAttachResult, error) {
	b.mu.Lock()
	b.attachCalls++
	host, refuse := b.shellVT, b.shellVTRefuse
	b.mu.Unlock()
	if refuse || host == nil {
		return remote.ShellAttachResult{}, remote.ErrUnsupported
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	existing := host.mirrors[id]
	if existing != nil {
		existing.Reset()
	} else {
		mirror, err := host.term.NewMirror()
		if err != nil {
			return remote.ShellAttachResult{}, remote.ErrUnsupported
		}
		host.mirrors[id] = mirror
	}
	if cols > 0 && rows > 0 {
		host.term.Resize(cols, rows)
	}
	c, r := host.term.Size()
	return remote.ShellAttachResult{Cols: c, Rows: r}, nil
}

func (b *remotePanelTestBackend) ShellFrame(id string) (remote.ShellFrame, bool) {
	host := b.shellVTHost()
	if host == nil {
		return remote.ShellFrame{}, false
	}
	host.mu.Lock()
	mirror := host.mirrors[id]
	host.mu.Unlock()
	if mirror == nil {
		return remote.ShellFrame{}, false
	}
	data, _ := mirror.Frame()
	if len(data) == 0 {
		return remote.ShellFrame{}, false
	}
	cols, rows := host.term.Size()
	return remote.ShellFrame{Cols: cols, Rows: rows, Data: data, AtMS: time.Now().UnixMilli()}, true
}

func (b *remotePanelTestBackend) ShellRaw(data []byte) error {
	host := b.shellVTHost()
	if host == nil {
		return remote.ErrNotReady
	}
	host.mu.Lock()
	host.raw = append(host.raw, append([]byte(nil), data...))
	host.mu.Unlock()
	return nil
}

func (b *remotePanelTestBackend) ShellResize(cols, rows int) error {
	host := b.shellVTHost()
	if host == nil {
		return remote.ErrNotReady
	}
	host.mu.Lock()
	host.resizes = append(host.resizes, [2]int{cols, rows})
	host.mu.Unlock()
	host.term.Resize(cols, rows)
	return nil
}

func (b *remotePanelTestBackend) ShellDetach(id string) {
	host := b.shellVTHost()
	if host == nil {
		return
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	host.detaches = append(host.detaches, id)
	if mirror := host.mirrors[id]; mirror != nil {
		mirror.Close()
		delete(host.mirrors, id)
	}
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
		ReconcileEvery: time.Hour,
		DialTimeout:    250 * time.Millisecond,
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
		f.ui.do(t, func() {
			// The drawer and the Terminal tab hold real terminals and a
			// host-side mirror; a test that never closed them leaves both here.
			f.app.stopRemoteTerminal()
			a.stopRemoteChatLinks()
		})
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
