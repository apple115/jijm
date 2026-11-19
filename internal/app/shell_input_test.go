package app

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// keyScreen stands in for the terminal's focusable view and records what
// the keyboard delivered, so a test can tell which panel took a key.
type keyScreen struct {
	*fakeTermScreen
	label string
	mu    sync.Mutex
	typed string
	keys  []ui.Key
}

func newKeyScreen(label string) *keyScreen {
	return &keyScreen{fakeTermScreen: newFakeTermScreen(), label: label}
}

func (s *keyScreen) View(c *ui.Context) ui.Element {
	return ui.Box(c).Fill().Focusable().Label(s.label).HandleInput(func(ev ui.InputEvent) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch ev.Kind {
		case ui.InputText:
			s.typed += ev.Text
		case ui.InputKeyDown:
			s.keys = append(s.keys, ev.Key)
		}
		return true
	})
}

func (s *keyScreen) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.typed
}

func (s *keyScreen) pressed(k ui.Key) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, got := range s.keys {
		if got == k {
			return true
		}
	}
	return false
}

// shellFocusHarness is a shellHarness whose terminal screens take input, so
// the tests can see which element the keyboard reached. The Shell and the
// run Terminal use different labels because they share the inspector slot.
type shellFocusHarness struct {
	*shellHarness
	termPosted chan func()
}

func newShellFocusHarness(t *testing.T) *shellFocusHarness {
	t.Helper()
	h := &shellFocusHarness{
		shellHarness: newShellHarness(t),
		termPosted:   make(chan func(), 16),
	}
	a := h.app
	a.shell.newTerm = func(io.ReadWriteCloser, bool) (terminalScreen, error) {
		return newKeyScreen("Shell terminal"), nil
	}
	a.terminal.newTerm = func(io.ReadWriteCloser, bool) (terminalScreen, error) {
		return newKeyScreen("Run terminal"), nil
	}
	a.terminal.attach = func(_ context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
		return newFakeTermConn(address, opts.Cols, opts.Rows), nil
	}
	a.terminal.post = func(fn func()) { h.termPosted <- fn }
	t.Cleanup(a.stopTerminal)
	return h
}

func (h *shellFocusHarness) shellScreen() *keyScreen {
	item := h.app.terminals.selected
	if item == nil {
		return nil
	}
	s, _ := item.screen.(*keyScreen)
	return s
}

func (h *shellFocusHarness) waitTerminal(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		select {
		case fn := <-h.termPosted:
			fn()
		case <-time.After(time.Millisecond):
		}
	}
}

// openTerminalPage opens the first terminal from the sidebar's + control and
// returns the tester on its first live frame.
func (h *shellFocusHarness) openTerminalPage(t *testing.T) *ui.Tester {
	t.Helper()
	a := h.app
	a.cwd = "/w"
	a.git.open = false
	a.inspector.tab = inspectorGit
	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("new terminal"); err != nil {
		t.Fatalf("new terminal: %v", err)
	}
	h.waitFor("the terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()
	return tt
}

func requireFocused(t *testing.T, tt *ui.Tester, label, when string) {
	t.Helper()
	if !tt.Focused(label) {
		t.Fatalf("%s: %q does not have the keyboard", when, label)
	}
}

// TestTerminalPageTakesTypingAndEnter: the terminal page takes the keys and
// Enter, never leaving them in the composer where Enter would send a chat
// turn.
func TestTerminalPageTakesTypingAndEnter(t *testing.T) {
	h := newShellFocusHarness(t)
	tt := h.openTerminalPage(t)
	a := h.app

	requireFocused(t, tt, "Shell terminal", "after opening the terminal page")
	tt.Type("echo hi")
	tt.Key(0, ui.KeyEnter)

	screen := h.shellScreen()
	if screen == nil {
		t.Fatal("the terminal has no screen")
	}
	if got := screen.text(); got != "echo hi" {
		t.Fatalf("the terminal typed %q, want %q", got, "echo hi")
	}
	if !screen.pressed(ui.KeyEnter) {
		t.Fatal("Enter did not reach the terminal")
	}
	if a.draft != "" {
		t.Fatalf("the composer draft changed: %q", a.draft)
	}
}

// TestTerminalPageKeepsTheWorkerTerminal: a personal terminal page and the
// inspector's run terminal are independent surfaces.
func TestTerminalPageKeepsTheWorkerTerminal(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix", "claude", "run1"),
	}})
	a.selectRun("run1")
	a.git.open = true
	a.selectInspectorTab(inspectorTerminal)
	h.waitTerminal("run terminal live", func() bool { return a.terminal.phase == terminalLive })
	workerConn, workerScreen := a.terminal.conn, a.terminal.screen

	a.newTerminalFromSidebar()
	h.waitFor("the personal terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()

	if a.terminal.conn != workerConn || a.terminal.screen != workerScreen ||
		a.inspector.tab != inspectorTerminal || workerConn.(*fakeTermConn).isClosed() {
		t.Fatal("the terminal page replaced or closed the worker terminal")
	}
	requireFocused(t, tt, "Shell terminal", "after opening the terminal page")
	tt.Type("ls")
	if got := h.shellScreen().text(); got != "ls" {
		t.Fatalf("the terminal typed %q, want %q", got, "ls")
	}
	if a.draft != "" {
		t.Fatalf("the keys went to the composer: %q", a.draft)
	}
}

// TestTerminalPageKeepsEscape: Escape is not a global chord of this window,
// so it reaches the terminal's program like any other key.
func TestTerminalPageKeepsEscape(t *testing.T) {
	h := newShellFocusHarness(t)
	tt := h.openTerminalPage(t)
	screen := h.shellScreen()

	tt.Key(0, ui.KeyEscape)
	if screen == nil || !screen.pressed(ui.KeyEscape) {
		t.Fatal("Escape must reach the terminal")
	}
	if !h.app.terminalPageOpen() {
		t.Fatal("Escape closed the terminal page")
	}
	if h.app.terminals.selected == nil {
		t.Fatal("Escape dropped the selection")
	}
}

// TestTerminalPageReturnsKeyboardToComposer: leaving the page hands the
// keyboard back to the composer and keeps the draft.
func TestTerminalPageReturnsKeyboardToComposer(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	tt := h.openTerminalPage(t)
	screen := h.shellScreen()
	if err := tt.Click("message"); err == nil {
		// The page replaces the composer, so a click cannot reach it: the
		// selection is what leaves the page.
		t.Fatal("the composer was reachable under the terminal page")
	}

	a.leaveTerminalPage()
	tt.Frame()
	requireFocused(t, tt, "message", "after leaving the terminal page")
	tt.Type("hello")
	if a.draft != "hello" {
		t.Fatalf("the composer draft %q, want hello", a.draft)
	}
	if screen.text() != "" {
		t.Fatalf("the keys went to the terminal: %q", screen.text())
	}

	// Selecting the terminal again takes the keyboard back without starting
	// another Run.
	item := a.terminals.items[0]
	a.selectTerminal(item)
	h.waitFor("the terminal is reattached", func() bool { return item.phase == shellLive })
	tt.Frame()
	requireFocused(t, tt, "Shell terminal", "after selecting the terminal again")
	tt.Type("xyz")
	if got := h.shellScreen().text(); got != "xyz" {
		t.Fatalf("the terminal typed %q, want xyz", got)
	}
	if a.draft != "hello" {
		t.Fatalf("the composer draft changed: %q", a.draft)
	}
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("reselection started another Run: %d", len(specs))
	}
}

// TestTerminalRestartTypesIntoTheNewStream: a live restart replaces the
// screen; keys after it must reach the new stream, not the closed one.
func TestTerminalRestartTypesIntoTheNewStream(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	tt := h.openTerminalPage(t)
	old := h.shellScreen()
	oldAddress := a.terminals.selected.address

	if err := tt.Click("restart terminal"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	h.waitFor("the restarted terminal is live", func() bool {
		item := a.terminals.selected
		return item != nil && item.phase == shellLive && item.address != oldAddress
	})
	tt.Frame()
	tt.Frame()

	requireFocused(t, tt, "Shell terminal", "after restarting a live terminal")
	cur := h.shellScreen()
	if cur == nil || cur == old {
		t.Fatal("restart did not install a new screen")
	}
	tt.Type("ok")
	if cur.text() != "ok" {
		t.Fatalf("the new stream typed %q, want ok", cur.text())
	}
	if old.text() != "" {
		t.Fatalf("keys went to the closed stream: %q", old.text())
	}
	if a.draft != "" {
		t.Fatalf("the keys went to the composer: %q", a.draft)
	}
}

// TestTerminalExitAndRestartTakesKeyboard: a terminal that ended on its own
// is restarted from its exit row, and the new one takes the keys.
func TestTerminalExitAndRestartTakesKeyboard(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	tt := h.openTerminalPage(t)
	conn := h.connFor(a.terminals.selected.address)
	code := int32(0)
	conn.end(&hc.AttachCloseError{Reason: "exit", ExitCode: &code})
	h.waitFor("exited", func() bool { return selectedPhase(a) == shellExited })
	tt.Frame()

	if err := tt.Click("restart terminal"); err != nil {
		t.Fatalf("restart after exit: %v", err)
	}
	h.waitFor("live again", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()

	requireFocused(t, tt, "Shell terminal", "after restarting an exited terminal")
	tt.Type("z")
	if got := h.shellScreen().text(); got != "z" {
		t.Fatalf("the terminal typed %q, want z", got)
	}
}

// TestTerminalFailedStartRetryTakesKeyboard: a failed start shows the retry
// row, and the terminal it finally starts takes the keys.
func TestTerminalFailedStartRetryTakesKeyboard(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.cwd = "/w"
	a.git.open = false
	a.inspector.tab = inspectorGit
	h.runner.mu.Lock()
	h.runner.runErr = errors.New("hc: disconnected")
	h.runner.mu.Unlock()

	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("new terminal"); err != nil {
		t.Fatalf("new terminal: %v", err)
	}
	h.waitFor("failed", func() bool { return selectedPhase(a) == shellFailed })
	tt.Frame()

	h.runner.mu.Lock()
	h.runner.runErr = nil
	h.runner.mu.Unlock()
	if err := tt.Click("retry terminal"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	h.waitFor("live after retry", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()

	requireFocused(t, tt, "Shell terminal", "after a successful retry")
	tt.Type("r")
	if got := h.shellScreen().text(); got != "r" {
		t.Fatalf("the terminal typed %q, want r", got)
	}
}

// TestTerminalRestartKeepsLaidOutSize: a restart attaches the size the page
// last laid out. A frame that reports no size must not erase it, or the next
// start would fall back to the default grid.
func TestTerminalRestartKeepsLaidOutSize(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.cwd = "/w"
	h.attachSize = [2]uint16{120, 40}
	a.newTerminalFromSidebar()
	h.waitFor("live", func() bool { return selectedPhase(a) == shellLive })

	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	if a.shell.cols != 120 || a.shell.rows != 40 {
		t.Fatalf("laid-out size %dx%d, want 120x40", a.shell.cols, a.shell.rows)
	}

	// The next layout reports no size; the last good one stays.
	h.shellScreen().Resize(0, 0)
	tt.Frame()
	if a.shell.cols != 120 || a.shell.rows != 40 {
		t.Fatalf("a zero-size frame erased the size: %dx%d", a.shell.cols, a.shell.rows)
	}

	old := a.terminals.selected.address
	if err := tt.Click("restart terminal"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	h.waitFor("new terminal", func() bool {
		item := a.terminals.selected
		return item != nil && item.phase == shellLive && item.address != old
	})

	attaches := h.attachCalls()
	if len(attaches) != 2 {
		t.Fatalf("attach calls %d, want 2", len(attaches))
	}
	if got := attaches[1].opts; got.Cols != 120 || got.Rows != 40 {
		t.Fatalf("restart attach size %dx%d, want 120x40", got.Cols, got.Rows)
	}
}
