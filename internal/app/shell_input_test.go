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
	s, _ := h.app.shell.screen.(*keyScreen)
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

// openShellFromComposer starts the shell from the header tab, as a person
// does, and returns the tester on its first live frame.
func (h *shellFocusHarness) openShellFromComposer(t *testing.T) *ui.Tester {
	t.Helper()
	a := h.app
	a.cwd = "/w"
	a.git.open = false
	a.inspector.tab = inspectorGit
	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("本地"); err != nil {
		t.Fatalf("local terminal tab: %v", err)
	}
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	tt.Frame()
	return tt
}

func requireFocused(t *testing.T, tt *ui.Tester, label, when string) {
	t.Helper()
	if !tt.Focused(label) {
		t.Fatalf("%s: %q does not have the keyboard", when, label)
	}
}

// TestShellFromComposerTakesTypingAndEnter: the header tab opens a terminal
// that takes the keys and Enter, rather than leaving them in the composer
// where Enter would send a chat turn.
func TestShellFromComposerTakesTypingAndEnter(t *testing.T) {
	h := newShellFocusHarness(t)
	tt := h.openShellFromComposer(t)
	a := h.app

	requireFocused(t, tt, "Shell terminal", "after opening from the composer")
	tt.Type("echo hi")
	tt.Key(0, ui.KeyEnter)

	screen := h.shellScreen()
	if screen == nil {
		t.Fatal("the shell has no screen")
	}
	if got := screen.text(); got != "echo hi" {
		t.Fatalf("the shell typed %q, want %q", got, "echo hi")
	}
	if !screen.pressed(ui.KeyEnter) {
		t.Fatal("Enter did not reach the shell")
	}
	if a.draft != "" {
		t.Fatalf("the composer draft changed: %q", a.draft)
	}
}

// The local terminal leaves the worker's stream and selected inspector intact.
func TestShellDrawerPreservesWorkerTerminal(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix", "claude", "run1"),
	}})
	a.selectRun("run1")
	tt := h.openShellFromComposer(t)

	if err := tt.Click("close shell"); err != nil {
		t.Fatal(err)
	}
	a.git.open = true
	a.selectInspectorTab(inspectorTerminal)
	h.waitTerminal("run terminal live", func() bool { return a.terminal.phase == terminalLive })
	tt.Frame()
	workerConn, workerScreen := a.terminal.conn, a.terminal.screen

	if err := tt.Click("本地"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.terminal.conn != workerConn || a.terminal.screen != workerScreen ||
		a.inspector.tab != inspectorTerminal || workerConn.(*fakeTermConn).isClosed() {
		t.Fatal("personal drawer replaced or closed the worker terminal")
	}

	requireFocused(t, tt, "Shell terminal", "after reopening over the worker terminal")
	tt.Type("ls")
	if got := h.shellScreen().text(); got != "ls" {
		t.Fatalf("the shell typed %q, want %q", got, "ls")
	}
	if a.draft != "" {
		t.Fatalf("the keys went to the composer: %q", a.draft)
	}
}

// TestShellComposerEntryTakesKeyboardBack: opening the tab after the
// composer had the keyboard must give it back to the terminal.
func TestShellComposerEntryTakesKeyboardBack(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	tt := h.openShellFromComposer(t)

	if err := tt.Click("close shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatalf("composer: %v", err)
	}
	tt.Type("draft")
	if a.draft != "draft" {
		t.Fatalf("the composer did not take the text: %q", a.draft)
	}

	if err := tt.Click("本地"); err != nil {
		t.Fatalf("local terminal tab: %v", err)
	}
	tt.Frame()
	requireFocused(t, tt, "Shell terminal", "after the composer shell entry")
	tt.Type("q")
	if got := h.shellScreen().text(); got != "q" {
		t.Fatalf("the shell typed %q, want %q", got, "q")
	}
	if a.draft != "draft" {
		t.Fatalf("the composer lost its draft: %q", a.draft)
	}
}

// Reopening from the header tab returns keys to the shell and preserves the
// draft.
func TestShellDrawerEntryReturnsKeyboard(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.cwd = "/w"
	a.openShellPanel()
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()

	if err := tt.Click("close shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatalf("composer: %v", err)
	}
	tt.Type("draft")
	if a.draft != "draft" {
		t.Fatalf("the composer did not take the text: %q", a.draft)
	}

	if err := tt.Click("本地"); err != nil {
		t.Fatalf("local terminal tab: %v", err)
	}
	tt.Frame()
	requireFocused(t, tt, "Shell terminal", "after clicking the local terminal tab")
	tt.Type("x")
	if got := h.shellScreen().text(); got != "x" {
		t.Fatalf("the shell typed %q, want %q", got, "x")
	}
	if a.draft != "draft" {
		t.Fatalf("the composer lost its draft: %q", a.draft)
	}
}

// The terminal's focus request is spent once; dismissal returns keys to chat.
func TestShellDrawerFocusDoesNotStick(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.cwd = "/w"
	a.openShellPanel()
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()

	if err := tt.Click("close shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatalf("composer: %v", err)
	}
	tt.Type("draft")
	if a.draft != "draft" {
		t.Fatalf("the composer did not take the text: %q", a.draft)
	}

	if err := tt.Click("本地"); err != nil {
		t.Fatalf("local terminal tab: %v", err)
	}
	requireFocused(t, tt, "Shell terminal", "after clicking the local terminal tab")

	if err := tt.Click("对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireFocused(t, tt, "message", "after collapsing the terminal")
	tt.Type(" chat")
	if a.draft != "draft chat" {
		t.Fatalf("the composer draft %q, want %q", a.draft, "draft chat")
	}
	if got := h.shellScreen().text(); got != "" {
		t.Fatalf("a spent focus request took the keys back: %q", got)
	}
}

// TestShellComposerAndTerminalSwapKeyboard: the terminal keeps Escape and
// the keys while expanded; collapsing hands them to the composer and
// expanding again hands them back without losing either text.
func TestShellComposerAndTerminalSwapKeyboard(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	tt := h.openShellFromComposer(t)
	screen := h.shellScreen()

	tt.Key(0, ui.KeyEscape)
	if !a.shell.open || !screen.pressed(ui.KeyEscape) {
		t.Fatal("Escape must reach the terminal without collapsing the tab")
	}
	if err := tt.Click("对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireFocused(t, tt, "message", "after collapsing the terminal")
	tt.Type("hello")
	if a.draft != "hello" || screen.text() != "" {
		t.Fatalf("composer draft %q, shell typed %q", a.draft, screen.text())
	}

	if err := tt.Click("本地"); err != nil {
		t.Fatalf("local terminal tab: %v", err)
	}
	tt.Frame()
	requireFocused(t, tt, "Shell terminal", "after expanding the terminal again")
	tt.Type("xyz")
	if screen.text() != "xyz" {
		t.Fatalf("the shell typed %q, want %q", screen.text(), "xyz")
	}
	if a.draft != "hello" {
		t.Fatalf("the composer draft changed: %q", a.draft)
	}
}

// TestShellRestartTypesIntoTheNewStream: a live restart replaces the
// screen; keys after it must reach the new stream, not the closed one.
func TestShellRestartTypesIntoTheNewStream(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	tt := h.openShellFromComposer(t)
	old := h.shellScreen()
	oldAddress := a.shell.address

	if err := tt.Click("restart shell"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	h.waitFor("the restarted shell is live", func() bool {
		return a.shell.phase == shellLive && a.shell.address != oldAddress
	})
	tt.Frame()
	tt.Frame()

	requireFocused(t, tt, "Shell terminal", "after restarting a live shell")
	cur := h.shellScreen()
	if cur == nil || cur == old {
		t.Fatal("restart did not install a new screen")
	}
	tt.Type("ok")
	if cur.text() != "ok" {
		t.Fatalf("the new stream typed %q, want %q", cur.text(), "ok")
	}
	if old.text() != "" {
		t.Fatalf("keys went to the closed stream: %q", old.text())
	}
	if a.draft != "" {
		t.Fatalf("the keys went to the composer: %q", a.draft)
	}
}

// Dismissal preserves the same screen, stream and process; reopening takes
// the keyboard without losing terminal content.
func TestShellReopenTakesKeyboard(t *testing.T) {
	h := newShellFocusHarness(t)
	tt := h.openShellFromComposer(t)
	a := h.app
	screen, conn, address, gen := h.shellScreen(), a.shell.conn, a.shell.address, a.shell.gen
	tt.Type("before ")

	if err := tt.Click("close shell"); err != nil {
		t.Fatalf("close: %v", err)
	}
	tt.Frame()
	requireFocused(t, tt, "message", "after closing")
	if a.shell.open || a.shell.screen != screen || a.shell.conn != conn ||
		a.shell.address != address || a.shell.gen != gen || conn.(*fakeTermConn).isClosed() {
		t.Fatal("closing the drawer changed the shell session")
	}
	_, kills, rms, specs := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 || len(specs) != 1 {
		t.Fatalf("closing touched the process: kills=%v rms=%v starts=%d", kills, rms, len(specs))
	}
	if err := tt.Click("本地"); err != nil {
		t.Fatalf("local terminal tab after closing: %v", err)
	}
	h.waitFor("the reopened shell is live", func() bool { return a.shell.phase == shellLive })
	tt.Frame()

	requireFocused(t, tt, "Shell terminal", "after reopening the shell")
	tt.Type("again")
	if got := h.shellScreen().text(); got != "before again" {
		t.Fatalf("the shell typed %q, want %q", got, "before again")
	}
}

// TestShellExitAndRestartTakesKeyboard: a shell that ended on its own is
// restarted from its exit row, and the new terminal takes the keys.
func TestShellExitAndRestartTakesKeyboard(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	tt := h.openShellFromComposer(t)
	conn := h.connFor(a.shell.address)
	code := int32(0)
	conn.end(&hc.AttachCloseError{Reason: "exit", ExitCode: &code})
	h.waitFor("exited", func() bool { return a.shell.phase == shellExited })
	tt.Frame()

	if err := tt.Click("restart shell"); err != nil {
		t.Fatalf("restart after exit: %v", err)
	}
	h.waitFor("live again", func() bool { return a.shell.phase == shellLive })
	tt.Frame()

	requireFocused(t, tt, "Shell terminal", "after restarting an exited shell")
	tt.Type("z")
	if got := h.shellScreen().text(); got != "z" {
		t.Fatalf("the shell typed %q, want %q", got, "z")
	}
}

// TestShellFailedStartRetryTakesKeyboard: a failed start shows the retry
// row, and the terminal it finally starts takes the keys.
func TestShellFailedStartRetryTakesKeyboard(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.cwd = "/w"
	a.git.open = false
	a.inspector.tab = inspectorGit
	h.runner.mu.Lock()
	h.runner.runErr = errors.New("hc: disconnected")
	h.runner.mu.Unlock()

	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("本地"); err != nil {
		t.Fatalf("local terminal tab: %v", err)
	}
	h.waitFor("failed", func() bool { return a.shell.phase == shellFailed })
	tt.Frame()

	h.runner.mu.Lock()
	h.runner.runErr = nil
	h.runner.mu.Unlock()
	if err := tt.Click("retry shell"); err != nil {
		t.Fatalf("retry: %v", err)
	}
	h.waitFor("live after retry", func() bool { return a.shell.phase == shellLive })
	tt.Frame()

	requireFocused(t, tt, "Shell terminal", "after a successful retry")
	tt.Type("r")
	if got := h.shellScreen().text(); got != "r" {
		t.Fatalf("the shell typed %q, want %q", got, "r")
	}
}

// TestShellRestartKeepsLaidOutSize: a restart attaches the size the view
// last laid out. A frame that reports no size must not erase it, or the
// next start would fall back to the default grid.
func TestShellRestartKeepsLaidOutSize(t *testing.T) {
	h := newShellFocusHarness(t)
	a := h.app
	a.cwd = "/w"
	h.attachSize = [2]uint16{120, 40}
	a.openShellPanel()
	h.waitFor("shell live", func() bool { return a.shell.phase == shellLive })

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

	old := a.shell.address
	if err := tt.Click("restart shell"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	h.waitFor("new shell", func() bool {
		return a.shell.phase == shellLive && a.shell.address != old
	})

	attaches := h.attachCalls()
	if len(attaches) != 2 {
		t.Fatalf("attach calls %d, want 2", len(attaches))
	}
	if got := attaches[1].opts; got.Cols != 120 || got.Rows != 40 {
		t.Fatalf("restart attach size %dx%d, want 120x40", got.Cols, got.Rows)
	}
}
