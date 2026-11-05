package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// fakeShellRPC answers Run, Kill and Rm, recording the order so a test can
// check that a restart ends the old shell before starting a new one.
type fakeShellRPC struct {
	mu      sync.Mutex
	calls   []string
	specs   []hc.RunSpec
	kills   []string
	rms     []string
	gets    []string
	runErr  error
	killErr error
	// getState and getErr answer Get; the default is the live terminal hc
	// keeps after a stream drops.
	getState   string
	getErr     error
	getExit    *int32
	getReason  *string
	getGate    chan struct{}
	getEntered chan struct{}
	// rmFailures makes the next Rm calls fail, so retry behavior is visible.
	rmFailures int
	// runGate, when non-nil, holds every Run until the channel is closed.
	// It deliberately ignores cancellation, so a test can make hc answer
	// just as the panel moves on.
	runGate    chan struct{}
	runEntered chan struct{}
	// closed models the hc connection going away: Kill and Rm fail, as they
	// would after App.Stop called hc.Close.
	closed bool
}

// closeConnection makes later Kill and Rm calls fail with ErrNotConnected.
func (f *fakeShellRPC) closeConnection() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *fakeShellRPC) Run(_ context.Context, spec hc.RunSpec) (hc.RunResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "run")
	f.specs = append(f.specs, spec)
	n := len(f.specs)
	runErr, gate, entered := f.runErr, f.runGate, f.runEntered
	f.mu.Unlock()

	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	if runErr != nil {
		return hc.RunResult{}, runErr
	}
	return hc.RunResult{Terminal: hc.Terminal{
		Address: fmt.Sprintf("t%d", 40+n),
		State:   "live",
	}}, nil
}

func (f *fakeShellRPC) Get(_ context.Context, address string) (hc.Terminal, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "get")
	f.gets = append(f.gets, address)
	state, getErr, exit, reason := f.getState, f.getErr, f.getExit, f.getReason
	gate, entered, closed := f.getGate, f.getEntered, f.closed
	f.mu.Unlock()

	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	if closed {
		return hc.Terminal{}, hc.ErrNotConnected
	}
	if getErr != nil {
		return hc.Terminal{}, getErr
	}
	if state == "" {
		state = "live"
	}
	return hc.Terminal{
		Address:  address,
		State:    state,
		ExitCode: exit,
		Reason:   reason,
	}, nil
}

func (f *fakeShellRPC) Kill(_ context.Context, address string) (hc.Terminal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "kill")
	if f.closed {
		return hc.Terminal{}, hc.ErrNotConnected
	}
	f.kills = append(f.kills, address)
	if f.killErr != nil {
		return hc.Terminal{}, f.killErr
	}
	return hc.Terminal{Address: address, State: "finished"}, nil
}

func (f *fakeShellRPC) Rm(_ context.Context, address string) (hc.RemoveResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "rm")
	if f.closed {
		return hc.RemoveResult{}, hc.ErrNotConnected
	}
	f.rms = append(f.rms, address)
	if f.rmFailures > 0 {
		f.rmFailures--
		return hc.RemoveResult{}, errors.New("terminal is still live")
	}
	return hc.RemoveResult{Removed: address}, nil
}

func (f *fakeShellRPC) snapshot() (calls, kills, rms []string, specs []hc.RunSpec) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...), append([]string(nil), f.kills...),
		append([]string(nil), f.rms...), append([]hc.RunSpec(nil), f.specs...)
}

func (f *fakeShellRPC) getCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.gets...)
}

// shellHarness drives the Shell panel with a fake hc and an attach stream
// that never touches the network.
type shellHarness struct {
	t      *testing.T
	app    *App
	runner *fakeShellRPC
	posted chan func()

	mu         sync.Mutex
	attachCall []terminalAttachRecord
	conns      []*fakeTermConn
	screens    map[*fakeTermConn]*fakeTermScreen
	attachSize [2]uint16
	attachErr  error
	// attachGate holds every attach started after blockAttach, so a test can
	// move the panel on while a reattach is still opening.
	attachGate    chan struct{}
	attachEntered chan struct{}
}

func newShellHarness(t *testing.T) *shellHarness {
	t.Helper()
	h := &shellHarness{
		t:          t,
		app:        New(""),
		runner:     &fakeShellRPC{},
		posted:     make(chan func(), 64),
		screens:    make(map[*fakeTermConn]*fakeTermScreen),
		attachSize: [2]uint16{terminalDefaultCols, terminalDefaultRows},
	}
	a := h.app
	a.git.open = true
	a.shell.rpc = h.runner
	a.shell.attach = h.attach
	a.shell.newTerm = h.newTerm
	a.shell.post = func(fn func()) { h.posted <- fn }
	t.Cleanup(func() { a.clearShell() })
	return h
}

func (h *shellHarness) attach(_ context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
	h.mu.Lock()
	h.attachCall = append(h.attachCall, terminalAttachRecord{address: address, opts: opts})
	err, size := h.attachErr, h.attachSize
	gate, entered := h.attachGate, h.attachEntered
	h.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	if err != nil {
		return nil, err
	}
	conn := newFakeTermConn(address, size[0], size[1])
	h.mu.Lock()
	h.conns = append(h.conns, conn)
	h.mu.Unlock()
	return conn, nil
}

func (h *shellHarness) newTerm(conn io.ReadWriteCloser, _ bool) (terminalScreen, error) {
	screen := newFakeTermScreen()
	h.mu.Lock()
	if fc, ok := conn.(*fakeTermConn); ok {
		h.screens[fc] = screen
	}
	h.mu.Unlock()
	return screen, nil
}

// blockAttach holds every attach from now on until release runs, signalling
// each one that entered. A test sets it once the shell is already live.
func (h *shellHarness) blockAttach() (release func()) {
	gate := make(chan struct{})
	h.mu.Lock()
	h.attachGate = gate
	h.attachEntered = make(chan struct{}, 8)
	h.mu.Unlock()
	return func() { close(gate) }
}

func (h *shellHarness) waitAttachEntered() {
	h.t.Helper()
	h.mu.Lock()
	entered := h.attachEntered
	h.mu.Unlock()
	if entered == nil {
		h.t.Fatal("attach was not blocked")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case <-entered:
			return
		case fn := <-h.posted:
			fn()
		case <-time.After(time.Millisecond):
			if time.Now().After(deadline) {
				h.t.Fatal("attach never started")
			}
		}
	}
}

func (h *shellHarness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		select {
		case fn := <-h.posted:
			fn()
		case <-time.After(time.Millisecond):
		}
	}
}

func (h *shellHarness) connFor(address string) *fakeTermConn {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.conns) - 1; i >= 0; i-- {
		if h.conns[i].address == address {
			return h.conns[i]
		}
	}
	return nil
}

func (h *shellHarness) screenFor(conn *fakeTermConn) *fakeTermScreen {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.screens[conn]
}

func (h *shellHarness) attachCalls() []terminalAttachRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]terminalAttachRecord(nil), h.attachCall...)
}

func shellRunTerminal(address, runID, cwd string) hc.Terminal {
	return hc.Terminal{
		Address:  address,
		State:    "live",
		Cwd:      cwd,
		Labels:   map[string]string{"jijm.run": runID, "jijm.kind": "claude"},
		Reported: true,
	}
}

func TestShellStartsOnProjectTarget(t *testing.T) {
	h := newShellHarness(t)
	t.Setenv("SHELL", "/bin/fish")
	h.attachSize = [2]uint16{120, 40}
	a := h.app
	a.cwd = "/local/work"
	a.projects = []Project{{ID: "p1", Path: "/srv/app", Machine: "box"}}
	a.selectedProjectID = "p1"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellRunTerminal("t7", "run1", "/srv/run"),
	}})
	a.selectRun("run1")

	a.selectInspectorTab(inspectorShell)
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })

	calls, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 || len(calls) != 1 {
		t.Fatalf("run calls %v specs %d", calls, len(specs))
	}
	spec := specs[0]
	// A remote target resolves its own login shell; the local $SHELL path
	// does not exist there.
	if !slices.Equal(spec.Argv, remoteShellArgv()) {
		t.Fatalf("argv %q, want the remote login shell %q", spec.Argv, remoteShellArgv())
	}
	for _, arg := range spec.Argv {
		if arg == "/bin/fish" {
			t.Fatalf("argv %q embeds the local $SHELL", spec.Argv)
		}
	}
	if spec.Cwd != "/srv/app" || spec.On != "box" {
		t.Fatalf("target on=%q cwd=%q, want the project", spec.On, spec.Cwd)
	}
	if !regexp.MustCompile(`^jijm-shell-[0-9a-f]{4}$`).MatchString(spec.Name) {
		t.Fatalf("name %q", spec.Name)
	}
	if spec.Labels[shellLabel] != "1" || !spec.NoParent {
		t.Fatalf("labels %v no_parent %v", spec.Labels, spec.NoParent)
	}
	if a.shell.address != "t41" || a.shell.on != "box" || a.shell.cwd != "/srv/app" {
		t.Fatalf("panel address=%q on=%q cwd=%q", a.shell.address, a.shell.on, a.shell.cwd)
	}

	attaches := h.attachCalls()
	if len(attaches) != 1 {
		t.Fatalf("attach calls %d", len(attaches))
	}
	if got := attaches[0]; got.address != "t41" ||
		got.opts.Cols != terminalDefaultCols || got.opts.Rows != terminalDefaultRows ||
		got.opts.Observe {
		t.Fatalf("attach %+v", got)
	}
	conn := h.connFor("t41")
	screen := h.screenFor(conn)
	if screen == nil {
		t.Fatal("no screen was built")
	}
	found := false
	for _, size := range screen.resizes {
		if size == [2]int{120, 40} {
			found = true
		}
	}
	if !found {
		t.Fatalf("screen was not sized from the stream: %v", screen.resizes)
	}

	tt := ui.NewTester(a.View, 1100, 720)
	for _, want := range []string{"shell tab", "/srv/app", "restart shell", "close shell"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestShellTargetFallsBackToRunThenLocal(t *testing.T) {
	t.Run("run", func(t *testing.T) {
		h := newShellHarness(t)
		a := h.app
		a.cwd = "/local/work"
		a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
			shellRunTerminal("box/t2", "run1", "/run/dir"),
		}})
		a.selectRun("run1")
		a.selectInspectorTab(inspectorShell)
		h.waitFor("live", func() bool { return a.shell.phase == shellLive })
		_, _, _, specs := h.runner.snapshot()
		if specs[0].On != "box" || specs[0].Cwd != "/run/dir" {
			t.Fatalf("target on=%q cwd=%q", specs[0].On, specs[0].Cwd)
		}
	})

	t.Run("local", func(t *testing.T) {
		h := newShellHarness(t)
		a := h.app
		a.cwd = "/local/work"
		a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: nil})
		a.selectInspectorTab(inspectorShell)
		h.waitFor("live", func() bool { return a.shell.phase == shellLive })
		_, _, _, specs := h.runner.snapshot()
		if specs[0].On != "" || specs[0].Cwd != "/local/work" {
			t.Fatalf("target on=%q cwd=%q", specs[0].On, specs[0].Cwd)
		}
	})
}

func TestShellKeepsRunningAcrossTabsAndSelection(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellRunTerminal("t7", "run1", "/one"),
		shellRunTerminal("t8", "run2", "/two"),
	}})
	a.selectRun("run1")
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	conn := h.connFor(a.shell.address)
	address := a.shell.address

	a.selectInspectorTab(inspectorGit)
	if conn.isClosed() {
		t.Fatal("leaving the tab closed the shell")
	}
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("leaving the tab ended the shell: kills %v rms %v", kills, rms)
	}
	if a.shell.phase != shellLive {
		t.Fatalf("phase %d after leaving the tab", a.shell.phase)
	}

	// A different run changes the worker Terminal, never this shell.
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{
		shellRunTerminal("t7", "run1", "/one"),
		shellRunTerminal("t8", "run2", "/two"),
	}})
	a.selectRun("run2")
	a.selectInspectorTab(inspectorShell)
	if a.shell.address != address || conn.isClosed() {
		t.Fatalf("selection replaced the shell: address %q", a.shell.address)
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("runs %d, want the original shell only", len(specs))
	}
	if n := len(h.attachCalls()); n != 1 {
		t.Fatalf("attach calls %d, want 1", n)
	}
}

func TestShellCloseKillsAndRemoves(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address
	conn := h.connFor(address)

	a.closeShell()
	if a.shell.phase != shellIdle || a.shell.address != "" ||
		a.shell.conn != nil || a.shell.screen != nil {
		t.Fatalf("close left phase=%d address=%q", a.shell.phase, a.shell.address)
	}
	if !conn.isClosed() {
		t.Fatal("close left the stream open")
	}
	h.waitFor("kill and rm", func() bool {
		calls, _, _, _ := h.runner.snapshot()
		return len(calls) >= 3
	})
	calls, kills, rms, _ := h.runner.snapshot()
	if strings.Join(calls, " ") != "run kill rm" {
		t.Fatalf("calls %v", calls)
	}
	if len(kills) != 1 || kills[0] != address || len(rms) != 1 || rms[0] != address {
		t.Fatalf("kills %v rms %v address %q", kills, rms, address)
	}
}

// blockRuns makes the fake hold every Run until release is called. hc is
// modelled as answering even though the panel already cancelled.
func (h *shellHarness) blockRuns() (release func()) {
	h.t.Helper()
	gate := make(chan struct{})
	h.runner.mu.Lock()
	h.runner.runGate = gate
	h.runner.runEntered = make(chan struct{}, 8)
	h.runner.mu.Unlock()
	return func() { close(gate) }
}

func (h *shellHarness) waitRunEntered() {
	h.t.Helper()
	h.runner.mu.Lock()
	entered := h.runner.runEntered
	h.runner.mu.Unlock()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		h.t.Fatal("Run never started")
	}
}

func hasCall(calls []string, want string) bool {
	for _, call := range calls {
		if call == want {
			return true
		}
	}
	return false
}

func TestShellCloseWhileStartingEndsTheTerminal(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitRunEntered()

	// hc has not answered yet, so the panel has no address; closing must
	// still end the terminal once Run returns.
	a.closeShell()
	release()

	h.waitFor("the started terminal is ended", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t41") && hasCall(rms, "t41")
	})
	if a.shell.phase != shellIdle || a.shell.address != "" {
		t.Fatalf("close left phase=%d address=%q", a.shell.phase, a.shell.address)
	}
	calls, _, _, _ := h.runner.snapshot()
	if !hasCall(calls, "run") {
		t.Fatalf("calls %v", calls)
	}
}

func TestShellRestartWhileStartingEndsOldAndStartsNew(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitRunEntered()

	a.restartShell()
	release()

	// Restart cannot wait for a Run still in flight: its address is unknown
	// until hc answers, and the UI thread must not block. That start's own
	// goroutine ends its terminal once the answer arrives, which can happen
	// after the new shell is already live. Wait for that cleanup rather than
	// assuming it came first.
	h.waitFor("the old terminal is ended and the new shell is live", func() bool {
		if a.shell.phase != shellLive || a.shell.address != "t42" {
			return false
		}
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t41") && hasCall(rms, "t41")
	})
	_, kills, rms, _ := h.runner.snapshot()
	if !hasCall(kills, "t41") || !hasCall(rms, "t41") {
		t.Fatalf("old terminal not ended: kills %v rms %v", kills, rms)
	}
	if a.shell.address == "t41" {
		t.Fatal("the restarted panel kept the old address")
	}
}

func TestShellStopWhileStartingWaitsForCleanup(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitRunEntered()

	// Release hc in the background: Stop must wait for the answering start
	// and its Kill/Rm before closing the connection.
	released := make(chan struct{})
	go func() {
		time.Sleep(20 * time.Millisecond)
		release()
		close(released)
	}()
	a.Stop()
	<-released

	_, kills, rms, _ := h.runner.snapshot()
	if !hasCall(kills, "t41") || !hasCall(rms, "t41") {
		t.Fatalf("Stop left a live shell: kills %v rms %v", kills, rms)
	}
}

// TestShellStopDuringSlowStartWaitsForCleanup: a Run may answer after its
// request was cancelled. Stop must keep waiting for that address, because
// hc closes when Stop returns; a Kill/Rm sent later cannot reach it.
func TestShellStopDuringSlowStartWaitsForCleanup(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitRunEntered()

	old := shellStopTimeout
	shellStopTimeout = 50 * time.Millisecond
	t.Cleanup(func() { shellStopTimeout = old })

	// hc answers well after the old short budget, while Stop is still
	// waiting under the fixed one.
	released := make(chan struct{})
	go func() {
		time.Sleep(200 * time.Millisecond)
		release()
		close(released)
	}()
	a.Stop()
	// Stop is the point at which hc would close: a late cleanup now cannot
	// reach it.
	h.runner.closeConnection()
	<-released

	_, kills, rms, _ := h.runner.snapshot()
	if !hasCall(kills, "t41") || !hasCall(rms, "t41") {
		t.Fatalf("Stop closed hc before the slow start was cleaned up: kills %v rms %v", kills, rms)
	}
}

// TestShellLocalUsesLocalShell: without a remote target, the local $SHELL is
// still the right program.
func TestShellLocalUsesLocalShell(t *testing.T) {
	h := newShellHarness(t)
	t.Setenv("SHELL", "/bin/fish")
	a := h.app
	a.cwd = "/local/work"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 || !slices.Equal(specs[0].Argv, []string{"/bin/fish"}) {
		t.Fatalf("argv %q, want the local $SHELL", specs[0].Argv)
	}
}

// TestShellStaleStartReplyEndsTheTerminal covers the window the old code
// lost: Run had answered, but the panel's generation changed before the
// posted reply was handled.
func TestShellStaleStartReplyEndsTheTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	start := a.registerShellStart()
	if !start.setAddress("t99") {
		t.Fatal("a fresh start should own its address")
	}
	gen := a.shell.gen
	a.clearShell()
	a.finishShellStart(gen, start, "t99", nil, nil, nil)

	h.waitFor("the stale terminal is ended", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t99") && hasCall(rms, "t99")
	})
}

func TestShellKillRmRetriesRemoveAndRecordsFailures(t *testing.T) {
	h := newShellHarness(t)
	a := h.app

	h.runner.mu.Lock()
	h.runner.rmFailures = 1
	h.runner.mu.Unlock()
	a.shellKillRm("t1")
	calls, kills, rms, _ := h.runner.snapshot()
	if strings.Join(calls, " ") != "kill rm rm" || len(kills) != 1 || len(rms) != 2 {
		t.Fatalf("retry calls %v kills %v rms %v", calls, kills, rms)
	}
	if got := a.shellCleanupError(); got != "" {
		t.Fatalf("a successful retry was recorded as failure: %q", got)
	}

	h.runner.mu.Lock()
	h.runner.rmFailures = 100
	h.runner.killErr = errors.New("kill refused")
	h.runner.mu.Unlock()
	a.shellKillRm("t2")
	msg := a.shellCleanupError()
	if !strings.Contains(msg, "kill t2") || !strings.Contains(msg, "rm t2") {
		t.Fatalf("cleanup failures were not recorded: %q", msg)
	}
}

func TestShellExitShowsCodeAndRestartReplacesIt(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	oldAddress := a.shell.address
	oldConn := h.connFor(oldAddress)

	code := int32(7)
	oldConn.end(&hc.AttachCloseError{Reason: "exit", ExitCode: &code})
	h.waitFor("exited", func() bool { return a.shell.phase == shellExited })

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("退出码 7") || !tt.HasText("restart shell") {
		t.Fatalf("exit state missing: %q", tt.Texts())
	}

	a.restartShell()
	h.waitFor("new shell", func() bool {
		return a.shell.phase == shellLive && a.shell.address != oldAddress
	})
	calls, kills, rms, specs := h.runner.snapshot()
	if strings.Join(calls, " ") != "run kill rm run" {
		t.Fatalf("calls %v, want kill and rm before the new run", calls)
	}
	if len(specs) != 2 {
		t.Fatalf("runs %d", len(specs))
	}
	if kills[0] != oldAddress || rms[0] != oldAddress {
		t.Fatalf("kills %v rms %v, want %q", kills, rms, oldAddress)
	}
	if !oldConn.isClosed() {
		t.Fatal("restart left the old stream open")
	}
}

// TestShellReattachesWhenStreamDropsButTerminalLives: a bare EOF is not a
// program exit. hc still reports the terminal live, so the panel attaches the
// same address again at the last laid-out size and goes back to live without
// touching the terminal.
func TestShellReattachesWhenStreamDropsButTerminalLives(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	address, name := a.shell.address, a.shell.name
	on, cwd := a.shell.on, a.shell.cwd
	oldConn := h.connFor(address)
	oldScreen := h.screenFor(oldConn)
	a.shell.cols, a.shell.rows = 133, 41

	oldConn.end(io.EOF)
	h.waitFor("reattached", func() bool {
		return a.shell.phase == shellLive && len(h.attachCalls()) == 2
	})

	attaches := h.attachCalls()
	if got := attaches[1]; got.address != address ||
		got.opts.Cols != 133 || got.opts.Rows != 41 {
		t.Fatalf("reattach %+v, want %s at 133x41", got, address)
	}
	if got := h.runner.getCalls(); len(got) != 1 || got[0] != address {
		t.Fatalf("liveness checks %v, want one for %q", got, address)
	}
	newConn := h.connFor(address)
	if newConn == oldConn {
		t.Fatal("the panel kept the dead stream")
	}
	if got := h.screenFor(newConn); got == nil || a.shell.screen != got {
		t.Fatalf("new screen %v is not the one shown", got)
	}
	if !oldScreen.isClosed() {
		t.Fatal("the screen of the dropped stream was kept")
	}
	// The terminal is the same shell: its identity and target survive.
	if a.shell.address != address || a.shell.name != name ||
		a.shell.on != on || a.shell.cwd != cwd {
		t.Fatalf("reattach changed the shell: address=%q name=%q on=%q cwd=%q",
			a.shell.address, a.shell.name, a.shell.on, a.shell.cwd)
	}
	if a.shell.retries != 0 || a.shell.retryTimer != nil {
		t.Fatalf("reconnect state left behind: retries=%d timer=%v", a.shell.retries, a.shell.retryTimer)
	}
	// A broken stream must never end the terminal.
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("reattach ended the terminal: kills %v rms %v", kills, rms)
	}
}

// TestShellStreamDropWhenTerminalIsGoneShowsCleanExit: hc says the terminal
// no longer exists, so the shell ended while the stream was down. The panel
// shows an exit state with a readable reason, never a bare EOF.
func TestShellStreamDropWhenTerminalIsGoneShowsCleanExit(t *testing.T) {
	for _, tc := range []struct {
		name string
		get  func(*fakeShellRPC)
	}{
		{"not found", func(f *fakeShellRPC) {
			f.getErr = &hc.RPCError{Code: -32000, Message: "not_found"}
		}},
		{"finished without facts", func(f *fakeShellRPC) { f.getState = "finished" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newShellHarness(t)
			a := h.app
			a.cwd = "/w"
			a.selectInspectorTab(inspectorShell)
			h.waitFor("live", func() bool { return a.shell.phase == shellLive })
			address := a.shell.address
			h.runner.mu.Lock()
			tc.get(h.runner)
			h.runner.mu.Unlock()

			h.connFor(address).end(io.EOF)
			h.waitFor("exited", func() bool { return a.shell.phase == shellExited })

			if n := len(h.attachCalls()); n != 1 {
				t.Fatalf("attach calls %d, want no reattach", n)
			}
			text, ok := shellExitSummary(a.shell.exitErr)
			if text != errShellConnectionLost.Error() || ok {
				t.Fatalf("summary %q ok=%v, want the lost connection", text, ok)
			}
			tt := ui.NewTester(a.View, 1100, 720)
			if !tt.HasText(errShellConnectionLost.Error()) {
				t.Fatalf("clean exit message missing: %q", tt.Texts())
			}
			if strings.Contains(strings.Join(tt.Texts(), " "), "EOF") {
				t.Fatalf("a bare EOF reached the panel: %q", tt.Texts())
			}
			_, kills, rms, _ := h.runner.snapshot()
			if len(kills) != 0 || len(rms) != 0 {
				t.Fatalf("a gone terminal was ended again: kills %v rms %v", kills, rms)
			}
		})
	}
}

// TestShellExitCodeDoesNotReattach: the core's CLOSE carried the program's
// exit code, so the shell really ended; there is nothing to ask hc about.
func TestShellExitCodeDoesNotReattach(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address

	code := int32(3)
	h.connFor(address).end(&hc.AttachCloseError{Reason: "exit", ExitCode: &code})
	h.waitFor("exited", func() bool { return a.shell.phase == shellExited })

	if got := h.runner.getCalls(); len(got) != 0 {
		t.Fatalf("a real exit asked hc about the terminal: %v", got)
	}
	if n := len(h.attachCalls()); n != 1 {
		t.Fatalf("attach calls %d, want no reattach", n)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("退出码 3") {
		t.Fatalf("exit code missing: %q", tt.Texts())
	}
}

// TestShellCloseWhileReattachPendingCancelsIt covers the generation guard:
// a close or restart while a reattach is opening stops the attempt and any
// stream that still arrives is closed, not installed.
func TestShellCloseWhileReattachPendingCancelsIt(t *testing.T) {
	setup := func(t *testing.T) (*shellHarness, *App, string, *fakeTermConn) {
		h := newShellHarness(t)
		a := h.app
		a.cwd = "/w"
		a.selectInspectorTab(inspectorShell)
		h.waitFor("live", func() bool { return a.shell.phase == shellLive })
		address := a.shell.address
		conn := h.connFor(address)
		return h, a, address, conn
	}

	t.Run("close", func(t *testing.T) {
		h, a, address, conn := setup(t)
		release := h.blockAttach()
		conn.end(io.EOF)
		h.waitAttachEntered()

		a.closeShell()
		release()

		h.waitFor("the late stream is closed", func() bool {
			late := h.connFor(address)
			return late != nil && late != conn && late.isClosed()
		})
		if a.shell.phase != shellIdle || a.shell.address != "" || a.shell.retryTimer != nil {
			t.Fatalf("close left phase=%d address=%q", a.shell.phase, a.shell.address)
		}
		// Close still ends the terminal it owns.
		h.waitFor("close ends the terminal", func() bool {
			_, kills, rms, _ := h.runner.snapshot()
			return hasCall(kills, address) && hasCall(rms, address)
		})
	})

	t.Run("restart", func(t *testing.T) {
		h, a, address, conn := setup(t)
		release := h.blockAttach()
		conn.end(io.EOF)
		h.waitAttachEntered()

		a.restartShell()
		release()

		h.waitFor("the new shell is live", func() bool {
			return a.shell.phase == shellLive && a.shell.address != address
		})
		h.waitFor("the late stream is closed", func() bool {
			late := h.connFor(address)
			return late != nil && late != conn && late.isClosed()
		})
		_, kills, _, _ := h.runner.snapshot()
		if !hasCall(kills, address) {
			t.Fatalf("restart did not end the old terminal: kills %v", kills)
		}
	})
}

// TestShellStreamDropAfterPersonExitShowsCleanExit: the person typed exit
// while the stream happened to drop first. hc still reports the finished
// terminal and its exit code, so the panel shows that rather than "EOF".
func TestShellStreamDropAfterPersonExitShowsCleanExit(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	h.runner.getState = "finished"
	code := int32(0)
	reason := "exit"
	h.runner.getExit = &code
	h.runner.getReason = &reason
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })

	h.connFor(a.shell.address).end(io.EOF)
	h.waitFor("exited", func() bool { return a.shell.phase == shellExited })

	if n := len(h.attachCalls()); n != 1 {
		t.Fatalf("attach calls %d, want no reattach", n)
	}
	text, ok := shellExitSummary(a.shell.exitErr)
	if text != "退出码 0" || !ok {
		t.Fatalf("summary %q ok=%v, want a clean exit", text, ok)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("退出码 0") {
		t.Fatalf("clean exit missing: %q", tt.Texts())
	}
}

// TestShellReattachRetriesWhenHCDoesNotAnswer: a failed liveness check is
// retried on the bounded backoff, and the shell recovers once hc answers.
func TestShellReattachRetriesWhenHCDoesNotAnswer(t *testing.T) {
	old := shellReconnectDelays
	shellReconnectDelays = []time.Duration{0, 5 * time.Millisecond, 5 * time.Millisecond}
	t.Cleanup(func() { shellReconnectDelays = old })

	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	h.runner.getErr = hc.ErrNotConnected
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address

	h.connFor(address).end(io.EOF)
	h.waitFor("first liveness check", func() bool { return len(h.runner.getCalls()) == 1 })
	h.runner.mu.Lock()
	h.runner.getErr = nil
	h.runner.mu.Unlock()

	h.waitFor("reattached", func() bool {
		return a.shell.phase == shellLive && len(h.attachCalls()) == 2
	})
}

func TestShellStopKillsAndRemoves(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	a.selectInspectorTab(inspectorShell)
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address

	a.Stop()
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 1 || kills[0] != address ||
		len(rms) != 1 || rms[0] != address {
		t.Fatalf("stop kills %v rms %v address %q", kills, rms, address)
	}
	if a.shell.phase != shellIdle || a.shell.address != "" {
		t.Fatalf("stop left phase=%d address=%q", a.shell.phase, a.shell.address)
	}
}

func TestShellFailureShowsErrorAndRetries(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	h.runner.runErr = errors.New("hc: disconnected")
	a.selectInspectorTab(inspectorShell)
	h.waitFor("failed", func() bool { return a.shell.phase == shellFailed })

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("hc: disconnected") || !tt.HasText("retry shell") {
		t.Fatalf("failure state missing: %q", tt.Texts())
	}

	h.runner.mu.Lock()
	h.runner.runErr = nil
	h.runner.mu.Unlock()
	a.restartShell()
	h.waitFor("live after retry", func() bool { return a.shell.phase == shellLive })
}

func TestShellWithoutHCIsAnErrorState(t *testing.T) {
	a := New("")
	a.git.open = true
	a.selectInspectorTab(inspectorShell)
	if a.shell.phase != shellFailed || !strings.Contains(a.shell.err, "hc") {
		t.Fatalf("phase %d err %q", a.shell.phase, a.shell.err)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("retry shell") {
		t.Fatalf("no retry state: %q", tt.Texts())
	}
}

func TestShellTerminalIsNotARun(t *testing.T) {
	a := New("")
	shellTerm := hc.Terminal{
		Address: "t9",
		State:   "live",
		Labels: map[string]string{
			shellLabel:     "1",
			"jijm.run":     "shellrun",
			"jijm.kind":    "claude",
			"jijm.chat":    "chat",
			"jijm.project": "p1",
		},
		Status:   &hc.Status{State: "done"},
		Reported: true,
	}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellTerm,
		shellRunTerminal("t7", "run1", "/w"),
	}})

	if len(a.runs) != 1 || a.runs[0].ID != "run1" {
		t.Fatalf("runs %+v", a.runs)
	}
	if _, ok := a.openCards["shellrun"]; ok {
		t.Fatal("the shell got a run card")
	}
	a.notifySeeded = true
	a.notified = map[string]bool{}
	a.watchNotifications(false)
	if len(a.notified) != 0 {
		t.Fatalf("the shell produced notifications: %v", a.notified)
	}
}

// TestComposerShellButtonOpensShellTab: the composer's shell icon opens the
// inspector on the Shell tab and starts the person's shell, reusing the tab
// row's own panel and start path.
func TestComposerShellButtonOpensShellTab(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.inspector.tab = inspectorGit

	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("open shell"); err != nil {
		t.Fatalf("open shell button: %v", err)
	}

	if !a.git.open {
		t.Fatal("the inspector stayed closed")
	}
	if a.inspector.tab != inspectorShell {
		t.Fatalf("tab %d, want Shell", a.inspector.tab)
	}
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("shell runs %d, want 1", len(specs))
	}
	if !tt.HasText("open shell") {
		t.Fatalf("the button is not rendered: %q", tt.Texts())
	}
}

// TestComposerShellButtonDisabledWithoutHC: no shell client means no button:
// clicking it changes nothing.
func TestComposerShellButtonDisabledWithoutHC(t *testing.T) {
	a := New("")
	activeChat(t, a)

	tt := ui.NewTester(a.View, 1400, 800)
	if _, ok := tt.Find("open shell"); !ok {
		t.Fatalf("the disabled shell button is missing: %q", tt.Texts())
	}
	if err := tt.Click("open shell"); err != nil {
		t.Fatalf("open shell button: %v", err)
	}
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatal("a disabled shell button opened the inspector")
	}
}
