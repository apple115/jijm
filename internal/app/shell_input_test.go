package app

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/i18n"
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

func (s *keyScreen) View() ui.Element {
	return ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Focusable().Label(s.label).
		TextClient(s).
		OnKey(func(ev ui.KeyEvent) bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.keys = append(s.keys, ev.Key)
			return true
		})
}

func (s *keyScreen) InsertText(text string, replace bool, from, to int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if replace && from < len(s.typed) && to <= len(s.typed) && from <= to {
		s.typed = s.typed[:from] + text + s.typed[to:]
		return
	}
	s.typed += text
}

func (s *keyScreen) Compose(string, int, bool, int, int) {}
func (s *keyScreen) EndComposition()                     {}
func (s *keyScreen) TextInputState() ui.TextInputState   { return ui.TextInputState{} }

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
	tt := ui.NewTester(a.View, float32(1400), float32(800))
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
	tt := ui.NewTester(a.View, float32(1400), float32(800))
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

	tt := ui.NewTester(a.View, float32(1400), float32(800))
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
	if err := tt.Click("terminal actions"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("Restart terminal", "重启终端")); err != nil {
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
