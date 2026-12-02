package app

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	// killGate, when non-nil, holds every Kill until it is closed, so a test
	// can navigate away while a restart is between its kill and its new Run.
	killGate    chan struct{}
	killEntered chan struct{}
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
	if entered := f.killEntered; entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	gate := f.killGate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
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
	t.Cleanup(func() {
		for _, item := range a.terminals.items {
			a.detachTerminal(item)
		}
	})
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
	if w, ok := conn.(publishWakeConn); ok {
		conn = w.terminalConn
	}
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

// blockRuns holds every Run until release runs, signalling each one that
// entered.
func (h *shellHarness) blockRuns() (release func()) {
	h.t.Helper()
	gate := make(chan struct{})
	h.runner.mu.Lock()
	h.runner.runGate = gate
	h.runner.runEntered = make(chan struct{}, 8)
	h.runner.mu.Unlock()
	return func() { close(gate) }
}

// blockKills holds every Kill until release runs, signalling each one that
// entered.
func (h *shellHarness) blockKills() (release func()) {
	h.t.Helper()
	gate := make(chan struct{})
	h.runner.mu.Lock()
	h.runner.killGate = gate
	h.runner.killEntered = make(chan struct{}, 8)
	h.runner.mu.Unlock()
	return func() { close(gate) }
}

func (h *shellHarness) waitKillEntered() {
	h.t.Helper()
	h.runner.mu.Lock()
	entered := h.runner.killEntered
	h.runner.mu.Unlock()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		h.t.Fatal("Kill never started")
	}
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

func shellRunTerminal(address, runID, cwd string) hc.Terminal {
	return hc.Terminal{
		Address:  address,
		State:    "live",
		Cwd:      cwd,
		Labels:   map[string]string{"jijm.run": runID, "jijm.kind": "claude"},
		Reported: true,
	}
}

// selectedPhase is the open terminal's phase, idle when no page is open.
func selectedPhase(a *App) shellPhase {
	if item := a.terminals.selected; item != nil {
		return item.phase
	}
	return shellIdle
}

// openTerminal starts a terminal the way the sidebar's + control does and
// waits for it to be live.
func openTerminal(t *testing.T, h *shellHarness) *terminalItem {
	t.Helper()
	a := h.app
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	if item == nil {
		t.Fatal("the + control opened no terminal")
	}
	h.waitFor("the terminal to go live", func() bool { return item.phase == shellLive })
	return item
}

// terminalWithLabels is one terminal of ours as hc reports it.
func terminalWithLabels(address, name, cwd string, state string) hc.Terminal {
	return hc.Terminal{
		Address: address,
		State:   state,
		Cwd:     cwd,
		Labels: map[string]string{
			terminalLabel:     "1",
			terminalNameLabel: name,
		},
	}
}

func TestTerminalStartsOnProjectTarget(t *testing.T) {
	h := newShellHarness(t)
	t.Setenv("SHELL", "/bin/fish")
	h.attachSize = [2]uint16{120, 40}
	a := h.app
	a.cwd = "/local/work"
	a.projects = []Project{{ID: "p1", Path: "/srv/app", Machine: "box"}}
	a.selectedProjectID = "p1"

	item := openTerminal(t, h)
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
	if spec.Cwd != "/srv/app" || spec.On != "box" {
		t.Fatalf("target on=%q cwd=%q, want the project", spec.On, spec.Cwd)
	}
	if !hc.ValidName(spec.Name) || spec.Name != item.hcName {
		t.Fatalf("name %q, want the row's legal hc name %q", spec.Name, item.hcName)
	}
	if spec.Labels[terminalLabel] != "1" || spec.Labels[terminalNameLabel] != "终端 1" || !spec.NoParent {
		t.Fatalf("labels %v no_parent %v", spec.Labels, spec.NoParent)
	}
	if spec.Labels[shellLabel] != "" {
		t.Fatalf("a new terminal still carries the legacy shell label: %v", spec.Labels)
	}
	if item.name != "终端 1" || item.host != "box" || item.cwd != "/srv/app" {
		t.Fatalf("item name=%q host=%q cwd=%q", item.name, item.host, item.cwd)
	}
	if item.address != "t41" || item.phase != shellLive {
		t.Fatalf("item address=%q phase=%d", item.address, item.phase)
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
	for _, label := range []string{"terminal page", "terminal page header", "restart terminal", "close terminal"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing %q in %q", label, tt.Texts())
		}
	}
	for _, want := range []string{"终端 1", "box", "运行中"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %q", want, tt.Texts())
		}
	}
}

// TestTerminalDefaultTargetUsesHome: without a project the terminal opens in
// the person's home directory, not in whatever run was selected.
func TestTerminalDefaultTargetUsesHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/local/work"
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		shellRunTerminal("box/t2", "run1", "/run/dir"),
	}})
	a.selectRun("run1")

	openTerminal(t, h)
	_, _, _, specs := h.runner.snapshot()
	if spec := specs[0]; spec.On != "" || spec.Cwd != home {
		t.Fatalf("target on=%q cwd=%q, want this machine and %q", spec.On, spec.Cwd, home)
	}
}

// TestTerminalOnARemoteHostProjectStartsAtHome: a project bound to another
// jijm host has a path that does not exist on an hc machine, so its terminal
// starts on this machine at home instead of in a directory that is not here.
func TestTerminalOnARemoteHostProjectStartsAtHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	h := newShellHarness(t)
	a := h.app
	a.localDocs = nil
	a.projects = []Project{{ID: "p1", Path: "/srv/remote", HostID: "other-host"}}
	a.selectedProjectID = "p1"

	openTerminal(t, h)
	_, _, _, specs := h.runner.snapshot()
	if spec := specs[0]; spec.On != "" || spec.Cwd != home {
		t.Fatalf("target on=%q cwd=%q, want this machine and %q", spec.On, spec.Cwd, home)
	}
}

// TestTerminalNamesAndLabels: every terminal gets the next automatic name and
// its own label row, so the list is identifiable after a restart.
func TestTerminalNamesAndLabels(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	first := openTerminal(t, h)
	a.leaveTerminalPage()
	second := openTerminal(t, h)
	if first.name != "终端 1" || second.name != "终端 2" {
		t.Fatalf("names %q %q", first.name, second.name)
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 2 || specs[1].Labels[terminalNameLabel] != "终端 2" {
		t.Fatalf("specs %+v", specs)
	}
}

// TestTerminalSelectDetachesAndReattaches: only the open terminal holds a
// stream. Choosing another closes the previous stream without ending its
// program, and choosing it again asks hc and attaches the same address.
func TestTerminalSelectDetachesAndReattaches(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	first := openTerminal(t, h)
	a.leaveTerminalPage()
	a.cwd = "/two"
	second := openTerminal(t, h)
	firstConn := h.connFor(first.address)
	if !firstConn.isClosed() {
		t.Fatal("the first terminal's stream stayed open")
	}
	if first.phase != shellLive {
		t.Fatalf("the first terminal's program ended: phase %d", first.phase)
	}
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("switching pages ended a terminal: kills %v rms %v", kills, rms)
	}

	a.selectTerminal(first)
	h.waitFor("the first terminal is reattached", func() bool {
		return first.phase == shellLive && first.address == firstConn.address
	})
	if got := h.runner.getCalls(); len(got) != 1 || got[0] != firstConn.address {
		t.Fatalf("liveness checks %v, want one for %q", got, firstConn.address)
	}
	if second.conn != nil || second.screen != nil {
		t.Fatal("selecting the first terminal kept the second's stream")
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 2 {
		t.Fatalf("selecting started another Run: %d", len(specs))
	}
}

// TestTerminalRestartReplacesOnlyThatTerminal: restarting one row ends that
// terminal and starts a new one with the same name; a sibling keeps running.
func TestTerminalRestartReplacesOnlyThatTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	first := openTerminal(t, h)
	a.leaveTerminalPage()
	second := openTerminal(t, h)
	secondAddress := second.address
	a.selectTerminal(first)
	h.waitFor("the first terminal is live", func() bool { return first.phase == shellLive })
	oldAddress := first.address

	a.restartShell(first)
	h.waitFor("the first terminal is replaced", func() bool {
		return first.phase == shellLive && first.address != oldAddress && first.address != ""
	})
	_, kills, rms, specs := h.runner.snapshot()
	if !hasCall(kills, oldAddress) || !hasCall(rms, oldAddress) {
		t.Fatalf("restart did not end the old terminal: kills %v rms %v", kills, rms)
	}
	if hasCall(kills, secondAddress) || hasCall(rms, secondAddress) {
		t.Fatalf("restart ended a sibling: kills %v rms %v", kills, rms)
	}
	if second.address != secondAddress || second.phase != shellLive {
		t.Fatalf("the sibling changed: %+v", second)
	}
	if len(specs) != 3 || !hc.ValidName(specs[2].Name) || specs[2].Name != specs[0].Name {
		t.Fatalf("specs %+v, want the same legal hc name for the new Run", specs)
	}
}

// TestTerminalCloseKillsAndRemovesOnlyThatTerminal: closing is the one action
// that ends a program, and it leaves every other row alone.
func TestTerminalCloseKillsAndRemovesOnlyThatTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	first := openTerminal(t, h)
	a.leaveTerminalPage()
	second := openTerminal(t, h)
	address := first.address

	a.closeShell(first)
	h.waitFor("the closed terminal is ended", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, address) && hasCall(rms, address)
	})
	if len(a.terminals.items) != 1 || a.terminals.items[0] != second {
		t.Fatalf("close left %d rows", len(a.terminals.items))
	}
	if a.terminals.selected != second {
		t.Fatal("closing another terminal moved the page")
	}
}

// TestTerminalKeepsRunningWhenChatAndInspectorChange: terminal pages and chat
// pages are independent; nothing but closing a terminal ends it.
func TestTerminalKeepsRunningWhenChatAndInspectorChange(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	item := openTerminal(t, h)
	conn := h.connFor(item.address)

	a.selectInspectorTab(inspectorGit)
	if conn.isClosed() {
		t.Fatal("changing the inspector tab closed the terminal")
	}
	a.leaveTerminalPage()
	if !conn.isClosed() {
		t.Fatal("leaving the page left its stream attached")
	}
	if item.phase != shellLive {
		t.Fatalf("leaving the page ended the terminal: phase %d", item.phase)
	}
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("leaving the page ended a terminal: kills %v rms %v", kills, rms)
	}
}

// TestTerminalAdoptsLabeledTerminals: a launch finds its terminals in hc's own
// record by their label and names them the way they were left.
func TestTerminalAdoptsLabeledTerminals(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 4", "/code/jijm", "live"),
		terminalWithLabels("box/t6", "build", "/srv/build", "finished"),
		shellRunTerminal("t7", "run1", "/w"),
	}})

	if len(a.terminals.items) != 2 {
		t.Fatalf("adopted %d terminals, want 2: %+v", len(a.terminals.items), a.terminals.items)
	}
	live := a.terminalByAddress("t5")
	if live == nil || live.name != "终端 4" || live.host != "" || live.phase != shellLive || live.cwd != "/code/jijm" {
		t.Fatalf("live row %+v", live)
	}
	done := a.terminalByAddress("box/t6")
	if done == nil || done.name != "build" || done.host != "box" || done.phase != shellExited {
		t.Fatalf("finished row %+v", done)
	}
	// Adoption never starts or ends anything.
	if calls, kills, rms, _ := h.runner.snapshot(); len(calls) != 0 || len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("adoption touched hc: calls %v kills %v rms %v", calls, kills, rms)
	}
}

// TestTerminalAdoptsLegacyScopeShells: terminals an earlier build started for
// one chat or project are adopted once as ordinary rows, named in address
// order, and nothing is killed.
func TestTerminalAdoptsLegacyScopeShells(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	legacy := func(address, scope string, state string) hc.Terminal {
		return hc.Terminal{
			Address: address,
			State:   state,
			Cwd:     "/code/" + address,
			Labels: map[string]string{
				shellLabel:      "1",
				shellScopeLabel: scope,
			},
		}
	}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		legacy("t9", "aaaaaaaaaaaaaaaa", "live"),
		legacy("t8", "bbbbbbbbbbbbbbbb", "live"),
		legacy("t3", "cccccccccccccccc", "finished"),
	}})

	if len(a.terminals.items) != 3 {
		t.Fatalf("adopted %d legacy terminals", len(a.terminals.items))
	}
	// Address order, so the numbers are the same on every launch.
	for i, want := range []struct {
		address string
		name    string
	}{
		{"t3", "终端 1"},
		{"t8", "终端 2"},
		{"t9", "终端 3"},
	} {
		item := a.terminals.items[i]
		if item.address != want.address || item.name != want.name || !item.legacy {
			t.Fatalf("row %d = %+v, want %s named %s", i, item, want.address, want.name)
		}
	}
	if a.terminalByAddress("t9").phase != shellLive || a.terminalByAddress("t3").phase != shellExited {
		t.Fatalf("legacy states %+v", a.terminals.items)
	}
	if calls, kills, rms, _ := h.runner.snapshot(); len(calls) != 0 || len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("legacy adoption touched hc: calls %v kills %v rms %v", calls, kills, rms)
	}
	// A new terminal is numbered after the adopted ones.
	a.leaveTerminalPage()
	openTerminal(t, h)
	_, _, _, specs := h.runner.snapshot()
	if specs[len(specs)-1].Labels[terminalNameLabel] != "终端 4" {
		t.Fatalf("new terminal name %q, want 终端 4", specs[len(specs)-1].Labels[terminalNameLabel])
	}
}

// TestTerminalAdoptionAppliesSavedRename: hc keeps the original label, so a
// rename lives in the settings file and is applied only while the label still
// matches the terminal hc is now reporting.
func TestTerminalAdoptionAppliesSavedRename(t *testing.T) {
	settingsFile(t)
	h := newShellHarness(t)
	a := h.app
	a.cfg.TerminalNames = map[string]settingsTerminalName{
		"t5": {Label: "终端 1", Name: "构建"},
		"t6": {Label: "终端 9", Name: "不该出现"},
	}
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/w", "live"),
		terminalWithLabels("t6", "终端 2", "/w", "live"),
	}})
	if got := a.terminalByAddress("t5").name; got != "构建" {
		t.Fatalf("renamed terminal is %q", got)
	}
	if got := a.terminalByAddress("t6").name; got != "终端 2" {
		t.Fatalf("a stale rename was applied: %q", got)
	}

	// Renaming keeps the label and writes the record.
	if !a.renameTerminal("t5", "发布") {
		t.Fatal("rename was refused")
	}
	if a.terminalByAddress("t5").name != "发布" || a.terminalByAddress("t5").label != "终端 1" {
		t.Fatalf("rename changed the label: %+v", a.terminalByAddress("t5"))
	}
}

// TestTerminalSurvivesQuitAndIsAdoptedOnRelaunch: quitting detaches and never
// kills, and the next launch finds the same address by its label.
func TestTerminalSurvivesQuitAndIsAdoptedOnRelaunch(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	address, name := item.address, item.name

	a.stopShell()
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("quit ended a terminal: kills %v rms %v", kills, rms)
	}
	if len(a.terminals.items) != 0 || a.terminals.selected != nil {
		t.Fatal("quit kept the in-memory list")
	}

	next := New("")
	next.shell.rpc = h.runner
	next.shell.attach = h.attach
	next.shell.newTerm = h.newTerm
	next.shell.post = func(fn func()) { h.posted <- fn }
	t.Cleanup(func() {
		for _, it := range next.terminals.items {
			next.detachTerminal(it)
		}
	})
	next.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels(address, name, "/w", "live"),
	}})
	adopted := next.terminalByAddress(address)
	if adopted == nil || adopted.name != name || adopted.phase != shellLive {
		t.Fatalf("relaunch adopted %+v", adopted)
	}
	next.selectTerminal(adopted)
	h.waitFor("the adopted terminal attaches", func() bool { return adopted.phase == shellLive })
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("the relaunch started another Run: %d specs", len(specs))
	}
}

// TestTerminalStopLeavesEveryTerminalAlive: quitting closes the streams and
// keeps every terminal running in hc for the next launch.
func TestTerminalStopLeavesEveryTerminalAlive(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	conn := h.connFor(item.address)

	a.Stop()
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("stop killed a terminal: kills %v rms %v", kills, rms)
	}
	if !conn.isClosed() {
		t.Fatal("stop left the local stream open")
	}
	if len(a.terminals.items) != 0 {
		t.Fatal("stop kept the in-memory list")
	}
}

// TestTerminalCloseWhileStartingEndsTheTerminal: closing before hc answered
// still ends the terminal once the Run returns.
func TestTerminalCloseWhileStartingEndsTheTerminal(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	h.waitRunEntered()

	// hc has not answered yet, so the row has no address; closing must still
	// end the terminal once Run returns.
	a.closeShell(item)
	release()

	h.waitFor("the started terminal is ended", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t41") && hasCall(rms, "t41")
	})
	if len(a.terminals.items) != 0 || a.terminals.selected != nil {
		t.Fatalf("close left %d rows", len(a.terminals.items))
	}
}

// TestTerminalRestartWhileStartingEndsOldAndStartsNew: a restart cannot wait
// for a Run still in flight; that start's goroutine ends its terminal once hc
// answers, and the new one is already on its way.
func TestTerminalRestartWhileStartingEndsOldAndStartsNew(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	h.waitRunEntered()

	a.restartShell(item)
	release()

	h.waitFor("the old terminal is ended and the new one is live", func() bool {
		if item.phase != shellLive || item.address != "t42" {
			return false
		}
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t41") && hasCall(rms, "t41")
	})
	if item.address == "t41" {
		t.Fatal("the restarted row kept the old address")
	}
}

// TestTerminalStopWhileStartingWaitsAndPreserves: Stop must wait for an
// answering start so its terminal stays alive for the next launch instead of
// being killed after hc closed.
func TestTerminalStopWhileStartingWaitsAndPreserves(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockRuns()
	a := h.app
	a.cwd = "/w"
	a.newTerminalFromSidebar()
	h.waitRunEntered()
	starts := append([]*shellStart(nil), a.shell.starts...)
	if len(starts) != 1 {
		t.Fatalf("starts %d", len(starts))
	}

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
}

// TestTerminalLocalUsesLocalShell: without a remote target, the local $SHELL
// is still the right program, started as a login shell with color env.
func TestTerminalLocalUsesLocalShell(t *testing.T) {
	h := newShellHarness(t)
	t.Setenv("SHELL", "/bin/fish")
	a := h.app
	a.cwd = "/local/work"
	openTerminal(t, h)
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 || !slices.Equal(specs[0].Argv, []string{"/bin/fish", "-l"}) {
		t.Fatalf("argv %q, want the local login $SHELL", specs[0].Argv)
	}
	if specs[0].Env["TERM"] != "xterm-256color" || specs[0].Env["COLORTERM"] != "truecolor" ||
		specs[0].Env["CLICOLOR"] != "1" || specs[0].Env["SHELL"] != "/bin/fish" {
		t.Fatalf("env = %+v, want color and SHELL defaults", specs[0].Env)
	}
}

// TestTerminalStaleStartReplyEndsTheTerminal covers the window where Run had
// answered but a close or a restart superseded the start before the posted
// reply landed. A page that was merely left is not stale: that reply records
// the running terminal (TestTerminalLeftDuringStartKeepsRunning).
func TestTerminalStaleStartReplyEndsTheTerminal(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	item := &terminalItem{name: "终端 1", label: "终端 1"}
	a.terminals.items = []*terminalItem{item}
	start := a.registerShellStart()
	if !start.setAddress("t99") {
		t.Fatal("a fresh start should own its address")
	}
	gen := item.startGen
	a.detachTerminal(item)
	// A close or a restart, not a navigation, invalidates a start.
	item.startGen++
	a.finishShellStart(item, gen, start, "t99", nil, nil, nil)

	h.waitFor("the stale terminal is ended", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t99") && hasCall(rms, "t99")
	})
	if item.address != "" {
		t.Fatalf("a superseded reply installed its address: %q", item.address)
	}
}

func TestTerminalKillRmRetriesRemoveAndRecordsFailures(t *testing.T) {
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

func TestTerminalExitShowsCodeAndRestartReplacesIt(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	oldAddress := item.address
	oldConn := h.connFor(oldAddress)

	code := int32(7)
	oldConn.end(&hc.AttachCloseError{Reason: "exit", ExitCode: &code})
	h.waitFor("exited", func() bool { return item.phase == shellExited })

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("退出码 7") || len(tt.Texts()) == 0 {
		t.Fatalf("exit state missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("restart terminal"); !ok {
		t.Fatalf("the exit state has no restart: %q", tt.Texts())
	}

	a.restartShell(item)
	h.waitFor("new terminal", func() bool {
		return item.phase == shellLive && item.address != oldAddress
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

// TestTerminalReattachesWhenStreamDropsButTerminalLives: a bare EOF is not a
// program exit. hc still reports the terminal live, so the page attaches the
// same address again at the last laid-out size.
func TestTerminalReattachesWhenStreamDropsButTerminalLives(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	address, name := item.address, item.name
	host, cwd := item.host, item.cwd
	oldConn := h.connFor(address)
	oldScreen := h.screenFor(oldConn)
	a.shell.cols, a.shell.rows = 133, 41

	oldConn.end(io.EOF)
	h.waitFor("reattached", func() bool {
		return item.phase == shellLive && len(h.attachCalls()) == 2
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
		t.Fatal("the page kept the dead stream")
	}
	if got := h.screenFor(newConn); got == nil || item.screen != got {
		t.Fatalf("new screen %v is not the one shown", got)
	}
	if !oldScreen.isClosed() {
		t.Fatal("the screen of the dropped stream was kept")
	}
	// The terminal is the same one: its identity and target survive.
	if item.address != address || item.name != name || item.host != host || item.cwd != cwd {
		t.Fatalf("reattach changed the terminal: %+v", item)
	}
	if item.retries != 1 || item.retryTimer != nil {
		t.Fatalf("reattach lost its episode budget: retries=%d timer=%v", item.retries, item.retryTimer)
	}
	// A broken stream must never end the terminal.
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("reattach ended the terminal: kills %v rms %v", kills, rms)
	}
}

// A missing record cannot prove an exit; a finished record can. Both keep a
// readable state and never send Kill/Rm to an unavailable terminal.
func TestTerminalStreamDropWhenTerminalIsGoneShowsCleanExit(t *testing.T) {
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
			item := openTerminal(t, h)
			address := item.address
			h.runner.mu.Lock()
			tc.get(h.runner)
			h.runner.mu.Unlock()

			h.connFor(address).end(io.EOF)
			want := shellExited
			if tc.name == "not found" {
				want = shellFailed
			}
			h.waitFor("liveness resolved", func() bool { return item.phase == want })

			if n := len(h.attachCalls()); n != 1 {
				t.Fatalf("attach calls %d, want no reattach", n)
			}
			tt := ui.NewTester(a.View, 1100, 720)
			if want == shellExited {
				text, ok := shellExitSummary(item.exitErr)
				if text != errShellConnectionLost.Error() || ok || !tt.HasText(text) {
					t.Fatalf("summary %q ok=%v, want unknown exit facts", text, ok)
				}
			} else if item.exitErr != nil {
				t.Fatalf("a missing terminal falsely exited: %v", item.exitErr)
			}
			if strings.Contains(strings.Join(tt.Texts(), " "), "EOF") {
				t.Fatalf("a bare EOF reached the page: %q", tt.Texts())
			}
			_, kills, rms, _ := h.runner.snapshot()
			if len(kills) != 0 || len(rms) != 0 {
				t.Fatalf("a gone terminal was ended again: kills %v rms %v", kills, rms)
			}
		})
	}
}

// TestTerminalExitCodeDoesNotReattach: the core's CLOSE carried the program's
// exit code, so the terminal really ended; there is nothing to ask hc about.
func TestTerminalExitCodeDoesNotReattach(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	address := item.address

	code := int32(3)
	h.connFor(address).end(&hc.AttachCloseError{Reason: "exit", ExitCode: &code})
	h.waitFor("exited", func() bool { return item.phase == shellExited })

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

// TestTerminalCloseWhileReattachPendingCancelsIt covers the generation guard:
// leaving the page while a reattach opens stops the attempt, and the stream
// that still arrives is closed, not installed.
func TestTerminalCloseWhileReattachPendingCancelsIt(t *testing.T) {
	setup := func(t *testing.T) (*shellHarness, *terminalItem, *fakeTermConn) {
		h := newShellHarness(t)
		a := h.app
		a.cwd = "/w"
		item := openTerminal(t, h)
		return h, item, h.connFor(item.address)
	}

	t.Run("leave", func(t *testing.T) {
		h, item, conn := setup(t)
		address := item.address
		release := h.blockAttach()
		conn.end(io.EOF)
		h.waitAttachEntered()

		h.app.leaveTerminalPage()
		release()

		h.waitFor("the late stream is closed", func() bool {
			late := h.connFor(address)
			return late != nil && late != conn && late.isClosed()
		})
		if item.conn != nil || item.retryTimer != nil {
			t.Fatalf("leaving left a stream or a timer: %+v", item)
		}
	})

	t.Run("close", func(t *testing.T) {
		h, item, conn := setup(t)
		address := item.address
		release := h.blockAttach()
		conn.end(io.EOF)
		h.waitAttachEntered()

		h.app.closeShell(item)
		release()

		h.waitFor("the late stream is closed", func() bool {
			late := h.connFor(address)
			return late != nil && late != conn && late.isClosed()
		})
		h.waitFor("close ends the terminal", func() bool {
			_, kills, rms, _ := h.runner.snapshot()
			return hasCall(kills, address) && hasCall(rms, address)
		})
	})
}

// TestTerminalStreamDropAfterPersonExitShowsCleanExit: the person typed exit
// while the stream happened to drop first. hc still reports the finished
// terminal and its exit code, so the page shows that rather than "EOF".
func TestTerminalStreamDropAfterPersonExitShowsCleanExit(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	h.runner.getState = "finished"
	code := int32(0)
	reason := "exit"
	h.runner.getExit = &code
	h.runner.getReason = &reason
	item := openTerminal(t, h)

	h.connFor(item.address).end(io.EOF)
	h.waitFor("exited", func() bool { return item.phase == shellExited })

	if n := len(h.attachCalls()); n != 1 {
		t.Fatalf("attach calls %d, want no reattach", n)
	}
	text, ok := shellExitSummary(item.exitErr)
	if text != "退出码 0" || !ok {
		t.Fatalf("summary %q ok=%v, want a clean exit", text, ok)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("退出码 0") {
		t.Fatalf("clean exit missing: %q", tt.Texts())
	}
}

// TestTerminalReattachRetriesWhenHCDoesNotAnswer: a failed liveness check is
// retried on the bounded backoff, and the terminal recovers once hc answers.
func TestTerminalReattachRetriesWhenHCDoesNotAnswer(t *testing.T) {
	old := shellReconnectDelays
	shellReconnectDelays = []time.Duration{0, 5 * time.Millisecond, 5 * time.Millisecond}
	t.Cleanup(func() { shellReconnectDelays = old })

	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	h.runner.getErr = hc.ErrNotConnected
	item := openTerminal(t, h)
	address := item.address

	h.connFor(address).end(io.EOF)
	h.waitFor("first liveness check", func() bool { return len(h.runner.getCalls()) == 1 })
	h.runner.mu.Lock()
	h.runner.getErr = nil
	h.runner.mu.Unlock()

	h.waitFor("reattached", func() bool {
		return item.phase == shellLive && len(h.attachCalls()) == 2
	})
}

func TestTerminalFailureShowsErrorAndRetries(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	h.runner.runErr = errors.New("hc: disconnected")
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	h.waitFor("failed", func() bool { return item.phase == shellFailed })

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("hc: disconnected") {
		t.Fatalf("failure state missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("retry terminal"); !ok {
		t.Fatalf("the failure state has no retry: %q", tt.Texts())
	}

	h.runner.mu.Lock()
	h.runner.runErr = nil
	h.runner.mu.Unlock()
	a.retryShell(item)
	h.waitFor("live after retry", func() bool { return item.phase == shellLive })
}

// TestTerminalWithoutHCIsAnErrorState: the row and page explain a missing hc
// instead of pretending to have a terminal.
func TestTerminalWithoutHCIsAnErrorState(t *testing.T) {
	a := New("")
	activeChat(t, a)
	item := &terminalItem{name: "终端 1", label: "终端 1"}
	a.terminals.items = []*terminalItem{item}
	a.terminals.selected = item
	a.startShell(item)
	if item.phase != shellFailed || !strings.Contains(item.err, "hc") {
		t.Fatalf("phase %d err %q", item.phase, item.err)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if _, ok := tt.Find("retry terminal"); !ok {
		t.Fatalf("no retry state: %q", tt.Texts())
	}
	// The sidebar's + control is disabled with the reason, not silently dead.
	if _, ok := tt.Find("new terminal"); !ok {
		t.Fatalf("the + control is missing: %q", tt.Texts())
	}
	if !tt.HasText("hc 未连接") {
		t.Fatalf("the section does not explain the missing hc: %q", tt.Texts())
	}
}

func TestTerminalIsNotARun(t *testing.T) {
	a := New("")
	shellTerm := hc.Terminal{
		Address: "t9",
		State:   "live",
		Labels: map[string]string{
			terminalLabel:  "1",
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
		t.Fatal("the terminal got a run card")
	}
	a.notifySeeded = true
	a.notified = map[string]bool{}
	a.watchNotifications(false)
	if len(a.notified) != 0 {
		t.Fatalf("the terminal produced notifications: %v", a.notified)
	}
}

// TestTerminalAttachFailureStaysReadable: an attach that failed keeps its
// retry row even while hc reports the program live, because there is no
// stream behind a healthy-looking page.
func TestTerminalAttachFailureStaysReadable(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	h.attachErr = errors.New("workspace: needs_login")
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	h.waitFor("failed", func() bool { return item.phase == shellFailed })
	address := item.address
	if address == "" {
		t.Fatal("the attach failure discarded the created address")
	}

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels(address, item.label, "/w", "live"),
	}})
	if item.phase != shellFailed || item.err == "" {
		t.Fatalf("a live projection hid the attach failure: %+v", item)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if _, ok := tt.Find("retry terminal"); !ok {
		t.Fatalf("the retry row went away: %q", tt.Texts())
	}
}
