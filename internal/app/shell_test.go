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

	a.openShellPanel()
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
	if got := spec.Labels[shellScopeLabel]; got != shellScopeLabelValue(a.shell.scope) ||
		!regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(got) {
		t.Fatalf("scope label %q, want 16 hex digits derived from %q", got, a.shell.scope)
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
	for _, want := range []string{"local terminal", "box", "/srv/app", "restart shell", "close shell"} {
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
		a.openShellPanel()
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
		a.openShellPanel()
		h.waitFor("live", func() bool { return a.shell.phase == shellLive })
		_, _, _, specs := h.runner.snapshot()
		if specs[0].On != "" || specs[0].Cwd != "/local/work" {
			t.Fatalf("target on=%q cwd=%q", specs[0].On, specs[0].Cwd)
		}
	})
}

// TestShellKeepsRunningAcrossTabsAndSelection: inspector tabs never touch
// the personal shell, while a different selected-run target is a different
// scope. The old shell parks in hc, the drawer shows the new target, and
// selecting the first run again reattaches the original address without a
// second Run.
func TestShellKeepsRunningAcrossTabsAndSelection(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellRunTerminal("t7", "run1", "/one"),
		shellRunTerminal("t8", "run2", "/two"),
	}})
	a.selectRun("run1")
	a.openShellPanel()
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

	// A different run target is another scope: the first shell keeps
	// running in hc, but its stream and screen leave the UI.
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{
		shellRunTerminal("t7", "run1", "/one"),
		shellRunTerminal("t8", "run2", "/two"),
	}})
	a.selectRun("run2")
	h.waitFor("the second scope is live", func() bool {
		return a.shell.phase == shellLive && a.shell.address != address && a.shell.cwd == "/two"
	})
	if !conn.isClosed() {
		t.Fatal("the previous scope's stream stayed attached")
	}
	if host, cwd := a.shellDisplayTarget(); cwd != "/two" {
		t.Fatalf("drawer still shows %s:%s", host, cwd)
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 2 {
		t.Fatalf("scope switch ended or duplicated terminals: kills %v rms %v runs %d", kills, rms, len(specs))
	}

	// Returning reattaches the parked address; it never starts it again.
	a.selectRun("run1")
	h.waitFor("the first scope is reattached", func() bool {
		return a.shell.phase == shellLive && a.shell.address == address
	})
	if got := h.runner.getCalls(); len(got) != 1 || got[0] != address {
		t.Fatalf("resume checks %v, want one Get for %q", got, address)
	}
	reattached := 0
	for _, call := range h.attachCalls() {
		if call.address == address {
			reattached++
		}
	}
	if reattached != 2 {
		t.Fatalf("attach calls for %q = %d, want the original and one reattach", address, reattached)
	}
	_, _, _, specs = h.runner.snapshot()
	if len(specs) != 2 {
		t.Fatalf("returning started another Run: %d", len(specs))
	}
}

// A project's shell survives a switch away: the local stream and screen
// close, the hc terminal keeps its address, and returning asks hc for it
// before attaching again. The tab only ever describes the active scope.
func TestShellParksPerProjectAndReattachesOnReturn(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/local"
	a.git.open = false
	a.projects = []Project{
		{ID: "pa", Name: "A", Machine: "boxa", Path: "/proj/a"},
		{ID: "pb", Name: "B", Machine: "boxb", Path: "/proj/b"},
	}
	a.selectProject("pa")
	a.openShellPanel()
	h.waitFor("project A live", func() bool { return a.shell.phase == shellLive })
	addrA := a.shell.address
	connA := h.connFor(addrA)

	// Hiding the drawer and switching project must not end A's terminal.
	a.hideShellPanel()
	a.selectProject("pb")
	if a.shell.phase != shellIdle || a.shell.address != "" {
		t.Fatalf("new scope reused the old state: phase=%d address=%q", a.shell.phase, a.shell.address)
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 1 {
		t.Fatalf("parking A ended or restarted it: kills %v rms %v runs %d", kills, rms, len(specs))
	}
	if !connA.isClosed() {
		t.Fatal("A's stream stayed attached while another scope is active")
	}
	parkedA := shellScopeOf("project:pa:boxa:/proj/a", "boxa", "/proj/a")
	if p, ok := a.shell.parked[parkedA]; !ok || p.address != addrA || p.phase != shellLive || p.cwd != "/proj/a" {
		t.Fatalf("A was not parked intact: %+v ok=%v", p, ok)
	}

	// With the drawer closed the new scope stays idle and only previews
	// its own target; nothing shows or starts A's shell.
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if _, ok := tt.Find("local terminal tab idle"); !ok {
		t.Fatalf("the local terminal tab is missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("open shell"); ok {
		t.Fatalf("a local chat still draws the old shell entry: %v", tt.Texts())
	}
	if host, cwd := a.shellDisplayTarget(); host != "boxb" || cwd != "/proj/b" {
		t.Fatalf("display target %s:%s, want B", host, cwd)
	}
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("a hidden drawer started B: %d runs", len(specs))
	}

	// Opening the drawer starts B on B's target.
	a.openShellPanel()
	h.waitFor("project B live", func() bool {
		return a.shell.phase == shellLive && a.shell.address != addrA && a.shell.cwd == "/proj/b"
	})
	tt.Frame()
	if !tt.HasText("/proj/b") || tt.HasText("/proj/a") {
		t.Fatalf("drawer shows another scope's cwd: %v", tt.Texts())
	}
	if host, cwd := a.shellDisplayTarget(); host != "boxb" || cwd != "/proj/b" {
		t.Fatalf("display target %s:%s, want B", host, cwd)
	}

	// Returning reattaches A's address; it never starts a second Run.
	a.selectProject("pa")
	h.waitFor("project A reattached", func() bool {
		return a.shell.phase == shellLive && a.shell.address == addrA
	})
	if got := h.runner.getCalls(); len(got) != 1 || got[0] != addrA {
		t.Fatalf("resume checks %v, want one Get for %q", got, addrA)
	}
	attaches := 0
	for _, call := range h.attachCalls() {
		if call.address == addrA {
			attaches++
		}
	}
	if attaches != 2 {
		t.Fatalf("attach calls for %q = %d, want the original and one reattach", addrA, attaches)
	}
	if host, cwd := a.shellDisplayTarget(); host != "boxa" || cwd != "/proj/a" {
		t.Fatalf("display target %s:%s, want A", host, cwd)
	}
	_, kills, rms, specs = h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 2 {
		t.Fatalf("resume ended or restarted a terminal: kills %v rms %v runs %d", kills, rms, len(specs))
	}
	if _, ok := a.shell.parked[shellScopeOf("project:pb:boxb:/proj/b", "boxb", "/proj/b")]; !ok {
		t.Fatal("B's shell was not parked on the way back")
	}
}

// Restart belongs to the active scope: it replaces that scope's terminal
// and never parks, kills or restarts another scope's shell.
func TestShellRestartIsScopedToTheActiveProject(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{
		{ID: "pa", Name: "A", Machine: "boxa", Path: "/proj/a"},
		{ID: "pb", Name: "B", Machine: "boxb", Path: "/proj/b"},
	}
	a.selectProject("pa")
	a.openShellPanel()
	h.waitFor("A live", func() bool { return a.shell.phase == shellLive })
	addrA := a.shell.address

	a.selectProject("pb")
	h.waitFor("B live", func() bool { return a.shell.phase == shellLive && a.shell.cwd == "/proj/b" })
	addrB := a.shell.address

	a.restartShell()
	h.waitFor("B restarted", func() bool {
		return a.shell.phase == shellLive && a.shell.address != addrB && a.shell.cwd == "/proj/b"
	})
	_, kills, rms, _ := h.runner.snapshot()
	for _, address := range append(append([]string(nil), kills...), rms...) {
		if address == addrA {
			t.Fatalf("restart in B touched A: kills %v rms %v", kills, rms)
		}
	}
	if !hasCall(kills, addrB) || !hasCall(rms, addrB) {
		t.Fatalf("restart did not end B's old terminal: kills %v rms %v", kills, rms)
	}

	// A is still resumable after B restarted.
	a.selectProject("pa")
	h.waitFor("A resumed", func() bool { return a.shell.phase == shellLive && a.shell.address == addrA })
}

// Closing the active scope ends only its terminal. Another project's
// parked shell is still resumable afterwards.
func TestShellCloseOnlyAffectsActiveScope(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{
		{ID: "pa", Name: "A", Machine: "boxa", Path: "/proj/a"},
		{ID: "pb", Name: "B", Machine: "boxb", Path: "/proj/b"},
	}
	a.selectProject("pa")
	a.openShellPanel()
	h.waitFor("A live", func() bool { return a.shell.phase == shellLive })
	addrA := a.shell.address
	a.selectProject("pb")
	h.waitFor("B live", func() bool { return a.shell.phase == shellLive && a.shell.cwd == "/proj/b" })
	addrB := a.shell.address

	a.closeShell()
	if a.shell.phase != shellIdle || a.shell.address != "" {
		t.Fatalf("close left phase=%d address=%q", a.shell.phase, a.shell.address)
	}
	h.waitFor("B removed", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, addrB) && hasCall(rms, addrB)
	})
	_, kills, rms, _ := h.runner.snapshot()
	if hasCall(kills, addrA) || hasCall(rms, addrA) {
		t.Fatalf("close ended A's parked shell: kills %v rms %v", kills, rms)
	}

	a.selectProject("pa")
	h.waitFor("A resumed", func() bool { return a.shell.phase == shellLive && a.shell.address == addrA })
}

// App.Stop detaches every scope's local stream and forgets the parked
// entries, but leaves their terminals running in hc for the next launch to
// adopt by scope label.
func TestShellStopLeavesEveryScopeAlive(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{
		{ID: "pa", Name: "A", Machine: "boxa", Path: "/proj/a"},
		{ID: "pb", Name: "B", Machine: "boxb", Path: "/proj/b"},
	}
	a.selectProject("pa")
	a.openShellPanel()
	h.waitFor("A live", func() bool { return a.shell.phase == shellLive })
	addrA := a.shell.address
	a.selectProject("pb")
	h.waitFor("B live", func() bool { return a.shell.phase == shellLive && a.shell.cwd == "/proj/b" })
	addrB := a.shell.address
	if _, ok := a.shell.parked[shellScopeOf("project:pa:boxa:/proj/a", "boxa", "/proj/a")]; !ok {
		t.Fatal("A was not parked before Stop")
	}

	a.Stop()
	_, kills, rms, _ := h.runner.snapshot()
	if hasCall(kills, addrA) || hasCall(kills, addrB) ||
		hasCall(rms, addrA) || hasCall(rms, addrB) {
		t.Fatalf("Stop ended a terminal: kills %v rms %v", kills, rms)
	}
	if len(a.shell.parked) != 0 {
		t.Fatalf("Stop left parked shells: %v", a.shell.parked)
	}
	if a.shell.phase != shellIdle || a.shell.address != "" {
		t.Fatalf("Stop left phase=%d address=%q", a.shell.phase, a.shell.address)
	}
}

// A changed project path is a changed scope: the old terminal parks intact
// and a new one starts on the new path; going back reattaches the old
// address.
func TestShellProjectPathChangeIsANewScope(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{{ID: "p", Machine: "box", Path: "/old"}}
	a.selectProject("p")
	a.openShellPanel()
	h.waitFor("old path live", func() bool { return a.shell.phase == shellLive })
	addrOld := a.shell.address

	a.projects = []Project{{ID: "p", Machine: "box", Path: "/new"}}
	a.syncShellScope()
	h.waitFor("new path live", func() bool {
		return a.shell.phase == shellLive && a.shell.address != addrOld && a.shell.cwd == "/new"
	})
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 2 || specs[1].Cwd != "/new" {
		t.Fatalf("path change touched the old terminal: kills %v rms %v runs %v", kills, rms, specs)
	}

	a.projects = []Project{{ID: "p", Machine: "box", Path: "/old"}}
	a.syncShellScope()
	h.waitFor("old path reattached", func() bool {
		return a.shell.phase == shellLive && a.shell.address == addrOld
	})
	if got := h.runner.getCalls(); len(got) != 1 || got[0] != addrOld {
		t.Fatalf("path return checks %v, want one Get for %q", got, addrOld)
	}
}

func TestShellCloseKillsAndRemoves(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	a.openShellPanel()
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

// shellAdoptableTerminal builds an hc terminal record as an earlier jijm
// launch left it: labelled with the scope hash so adoption can find it.
func shellAdoptableTerminal(address, name, key, state, cwd string, created uint64) hc.Terminal {
	term := hc.Terminal{
		Address:   address,
		State:     state,
		Cwd:       cwd,
		CreatedMS: created,
		Labels: map[string]string{
			shellLabel:      "1",
			shellScopeLabel: shellScopeLabelValue(key),
		},
	}
	if name != "" {
		term.Name = &name
	}
	return term
}

// TestShellScopeLabelValueIsStableAndDistinct covers the identity a
// terminal carries across launches: a stable 16-hex digest of its scope key.
func TestShellScopeLabelValueIsStableAndDistinct(t *testing.T) {
	key := shellScopeOf("project:p1:box:/srv/app", "box", "/srv/app")
	got := shellScopeLabelValue(key)
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(got) {
		t.Fatalf("label %q, want 16 lowercase hex digits", got)
	}
	if again := shellScopeLabelValue(key); again != got {
		t.Fatalf("label is not stable: %q then %q", got, again)
	}
	if other := shellScopeLabelValue(key + "\x00other"); other == got {
		t.Fatalf("different scopes share the label %q", got)
	}
}

// TestShellAdoptsLiveTerminalFromAnEarlierLaunch: startup finds the scope's
// labelled terminal in hc's projection and reattaches it without a Run.
func TestShellAdoptsLiveTerminalFromAnEarlierLaunch(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{{ID: "p1", Name: "P", Machine: "box", Path: "/srv/app"}}
	a.selectProject("p1")
	key, _, _ := a.shellScopeKey()

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellAdoptableTerminal("box/t9", "jijm-shell-abcd", key, "live", "/srv/app", 42),
	}})

	h.waitFor("the previous launch's shell reattached", func() bool {
		return a.shell.phase == shellLive && a.shell.address == "box/t9"
	})
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 0 {
		t.Fatalf("adoption started a new Run: %v", specs)
	}
	if got := h.runner.getCalls(); len(got) != 1 || got[0] != "box/t9" {
		t.Fatalf("liveness checks %v, want one Get for box/t9", got)
	}
	attaches := h.attachCalls()
	if len(attaches) != 1 || attaches[0].address != "box/t9" {
		t.Fatalf("attach calls %+v, want box/t9", attaches)
	}
	if a.shell.name != "jijm-shell-abcd" || a.shell.on != "box" || a.shell.cwd != "/srv/app" {
		t.Fatalf("adopted metadata name=%q on=%q cwd=%q",
			a.shell.name, a.shell.on, a.shell.cwd)
	}
}

// TestShellAdoptionPrefersTheNewestLiveTerminal: stale duplicates must not
// win over the most recent live shell, and a finished one never does.
func TestShellAdoptionPrefersTheNewestLiveTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{{ID: "p1", Name: "P", Machine: "box", Path: "/srv/app"}}
	a.selectProject("p1")
	key, _, _ := a.shellScopeKey()

	exit := int32(0)
	finished := shellAdoptableTerminal("box/t4", "", key, "finished", "/srv/app", 3000)
	finished.ExitCode = &exit
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellAdoptableTerminal("box/t2", "", key, "live", "/srv/app", 100),
		finished,
		shellAdoptableTerminal("box/t3", "", key, "live", "/srv/app", 200),
	}})

	h.waitFor("the newest live terminal reattached", func() bool {
		return a.shell.phase == shellLive && a.shell.address == "box/t3"
	})
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 0 {
		t.Fatalf("adoption started a new Run: %v", specs)
	}
	if got := h.runner.getCalls(); len(got) != 1 || got[0] != "box/t3" {
		t.Fatalf("liveness checks %v, want only box/t3", got)
	}
}

// TestShellAdoptionRestoresAFinishedTerminal: a shell that ended while jijm
// was closed comes back with its exit facts, not as a new Run.
func TestShellAdoptionRestoresAFinishedTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{{ID: "p1", Name: "P", Machine: "box", Path: "/srv/app"}}
	a.selectProject("p1")
	key, _, _ := a.shellScopeKey()

	exit := int32(7)
	term := shellAdoptableTerminal("box/t9", "", key, "finished", "/srv/app", 42)
	term.ExitCode = &exit
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{term}})

	if a.shell.phase != shellExited || a.shell.address != "box/t9" {
		t.Fatalf("adopted phase=%d address=%q", a.shell.phase, a.shell.address)
	}
	text, ok := shellExitSummary(a.shell.exitErr)
	if text != "退出码 7" || ok {
		t.Fatalf("summary %q ok=%v, want the recorded failure", text, ok)
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 0 {
		t.Fatalf("adoption started a new Run: %v", specs)
	}
	if got := h.runner.getCalls(); len(got) != 0 {
		t.Fatalf("a finished terminal was checked for liveness: %v", got)
	}
	if attaches := h.attachCalls(); len(attaches) != 0 {
		t.Fatalf("a finished terminal was attached: %+v", attaches)
	}
}

// TestShellAdoptionIgnoresAnotherScopesTerminal: only the exact scope hash
// may be adopted. A foreign terminal or one from before the label existed
// is left alone and a normal Run starts instead.
func TestShellAdoptionIgnoresAnotherScopesTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{{ID: "p1", Name: "P", Machine: "box", Path: "/srv/app"}}
	a.selectProject("p1")
	other := shellScopeOf("project:p2:box:/elsewhere", "box", "/elsewhere")

	unlabelled := shellRunTerminal("box/t8", "run1", "/srv/app")
	unlabelled.Labels[shellLabel] = "1"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellAdoptableTerminal("box/t9", "", other, "live", "/elsewhere", 42),
		unlabelled,
	}})

	a.openShellPanel()
	h.waitFor("a fresh shell started", func() bool {
		return a.shell.phase == shellLive && a.shell.address == "t41"
	})
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("runs %d, want one fresh Run", len(specs))
	}
	if got := h.runner.getCalls(); len(got) != 0 {
		t.Fatalf("another scope's terminal was checked: %v", got)
	}
}

// TestShellSurvivesQuitAndIsAdoptedOnRelaunch simulates two jijm launches
// over one hc: the first leaves its shell running on Stop, and the second
// prefers the existing terminal found by the label over a new Run.
func TestShellSurvivesQuitAndIsAdoptedOnRelaunch(t *testing.T) {
	project := Project{ID: "p1", Name: "P", Machine: "box", Path: "/srv/app"}

	first := newShellHarness(t)
	a := first.app
	a.git.open = false
	a.projects = []Project{project}
	a.selectProject("p1")
	a.openShellPanel()
	first.waitFor("the first launch's shell", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address
	_, _, _, specs := first.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("first launch runs %d", len(specs))
	}
	leaving := specs[0]
	a.Stop()
	_, kills, rms, _ := first.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("quit ended the shell: kills %v rms %v", kills, rms)
	}

	second := newShellHarness(t)
	b := second.app
	b.git.open = false
	b.projects = []Project{project}
	b.selectProject("p1")
	b.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{{
		Address:   address,
		Name:      &leaving.Name,
		State:     "live",
		Labels:    leaving.Labels,
		Cwd:       leaving.Cwd,
		CreatedMS: 1,
	}}})
	b.openShellPanel()

	second.waitFor("the relaunch reattached the previous shell", func() bool {
		return b.shell.phase == shellLive && b.shell.address == address
	})
	_, _, _, secondSpecs := second.runner.snapshot()
	if len(secondSpecs) != 0 {
		t.Fatalf("the relaunch started a second Run: %v", secondSpecs)
	}
	if got := second.runner.getCalls(); len(got) != 1 || got[0] != address {
		t.Fatalf("liveness checks %v, want one Get for %q", got, address)
	}
	if attaches := second.attachCalls(); len(attaches) != 1 || attaches[0].address != address {
		t.Fatalf("attach calls %+v, want %q", attaches, address)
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
	a.openShellPanel()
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
	a.openShellPanel()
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

func TestShellStopWhileStartingWaitsAndPreserves(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.openShellPanel()
	h.waitRunEntered()
	starts := append([]*shellStart(nil), a.shell.starts...)
	if len(starts) != 1 {
		t.Fatalf("starts %d", len(starts))
	}

	// Release hc in the background: Stop must wait for the answering start
	// to observe the cancellation, then leave its terminal for adoption
	// instead of killing it.
	released := make(chan struct{})
	go func() {
		time.Sleep(20 * time.Millisecond)
		release()
		close(released)
	}()
	a.Stop()
	<-released

	select {
	case <-starts[0].done:
	default:
		t.Fatal("Stop returned before the in-flight start settled")
	}
	if !starts[0].preserved() {
		t.Fatal("Stop did not mark the in-flight start for the next launch")
	}
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("Stop ended the answering start: kills %v rms %v", kills, rms)
	}
	if a.shell.phase != shellIdle || a.shell.address != "" {
		t.Fatalf("Stop left phase=%d address=%q", a.shell.phase, a.shell.address)
	}
}

// TestShellStopDuringSlowStartWaitsAndPreserves: a Run may answer after its
// request was cancelled. Stop must keep waiting for that start to settle,
// because hc closes when Stop returns; the answering terminal stays alive
// with its scope label so the next launch can adopt it.
func TestShellStopDuringSlowStartWaitsAndPreserves(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.openShellPanel()
	h.waitRunEntered()
	starts := append([]*shellStart(nil), a.shell.starts...)
	if len(starts) != 1 {
		t.Fatalf("starts %d", len(starts))
	}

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
	select {
	case <-starts[0].done:
	default:
		t.Fatal("Stop closed hc before the slow start had settled")
	}
	h.runner.closeConnection()
	<-released

	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("Stop ended the slow start: kills %v rms %v", kills, rms)
	}
}

// TestShellLocalUsesLocalShell: without a remote target, the local $SHELL is
// still the right program.
func TestShellLocalUsesLocalShell(t *testing.T) {
	h := newShellHarness(t)
	t.Setenv("SHELL", "/bin/fish")
	a := h.app
	a.cwd = "/local/work"
	a.openShellPanel()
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
	a.openShellPanel()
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
	a.openShellPanel()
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
	if a.shell.retries != 1 || a.shell.retryTimer != nil {
		t.Fatalf("reattach lost its episode budget: retries=%d timer=%v", a.shell.retries, a.shell.retryTimer)
	}
	// A broken stream must never end the terminal.
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("reattach ended the terminal: kills %v rms %v", kills, rms)
	}
}

// A missing record cannot prove an exit; a finished record can. Both keep
// a readable state and never send Kill/Rm to an unavailable terminal.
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
			a.openShellPanel()
			h.waitFor("live", func() bool { return a.shell.phase == shellLive })
			address := a.shell.address
			h.runner.mu.Lock()
			tc.get(h.runner)
			h.runner.mu.Unlock()

			h.connFor(address).end(io.EOF)
			want := shellExited
			if tc.name == "not found" {
				want = shellFailed
			}
			h.waitFor("liveness resolved", func() bool { return a.shell.phase == want })

			if n := len(h.attachCalls()); n != 1 {
				t.Fatalf("attach calls %d, want no reattach", n)
			}
			tt := ui.NewTester(a.View, 1100, 720)
			if want == shellExited {
				text, ok := shellExitSummary(a.shell.exitErr)
				if text != errShellConnectionLost.Error() || ok || !tt.HasText(text) {
					t.Fatalf("summary %q ok=%v, want unknown exit facts", text, ok)
				}
			} else if a.shell.exitErr != nil || !tt.HasText("retry shell") {
				t.Fatalf("missing terminal falsely exited or has no retry: %v", tt.Texts())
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
	a.openShellPanel()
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
		a.openShellPanel()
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
	a.openShellPanel()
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
	a.openShellPanel()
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

func TestShellStopDetachesWithoutKilling(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	a.openShellPanel()
	h.waitFor("live", func() bool { return a.shell.phase == shellLive })
	address := a.shell.address
	conn := h.connFor(address)

	a.Stop()
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("stop killed live shell %q: kills %v rms %v", address, kills, rms)
	}
	if !conn.isClosed() {
		t.Fatal("stop left the local stream open")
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
	a.openShellPanel()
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
	a.openShellPanel()
	a.startShell()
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

// The header tab opens the personal shell without changing the inspector.
func TestComposerShellButtonOpensPopup(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.git.open = false
	a.inspector.tab = inspectorGit

	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("本地"); err != nil {
		t.Fatalf("本地 tab: %v", err)
	}

	if !a.shell.open || !a.shell.expanded {
		t.Fatal("the local terminal stayed collapsed")
	}
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatal("the shell changed the inspector")
	}
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 {
		t.Fatalf("shell runs %d, want 1", len(specs))
	}
	if _, ok := tt.Find("local terminal tab active"); !ok {
		t.Fatalf("the tab is not rendered: %q", tt.Texts())
	}
}

// TestComposerShellButtonDisabledWithoutHC: without an hc client the tab
// still opens and shows the failure with its retry, rather than doing
// nothing.
func TestComposerShellButtonDisabledWithoutHC(t *testing.T) {
	a := New("")
	activeChat(t, a)

	tt := ui.NewTester(a.View, 1400, 800)
	if _, ok := tt.Find("local terminal tab idle"); !ok {
		t.Fatalf("the local terminal tab is missing: %q", tt.Texts())
	}
	if err := tt.Click("本地"); err != nil {
		t.Fatalf("本地 tab: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("retry shell"); !ok {
		t.Fatalf("the no-hc failure state is not shown: %q", tt.Texts())
	}
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatal("the shell changed the inspector")
	}
}
