package app

import (
	"io"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// terminalsUIFixture is one project with one chat and a working hc seam, so
// the sidebar draws its 终端 section and the terminal page can open.
func terminalsUIFixture(t *testing.T) (*shellHarness, *ui.Tester) {
	t.Helper()
	h := newShellHarness(t)
	a := h.app
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	a.selectedProjectID = "p1"
	a.active().meta.ProjectID = "p1"
	a.active().meta.Title = "侧边栏终端"
	return h, ui.NewTester(a.View, float32(1280), float32(820))
}

// TestTerminalShortcutOpensOne: ⌘T starts a terminal from anywhere, without
// a picker and without touching the composer's draft.
func TestTerminalShortcutOpensOne(t *testing.T) {
	h, tt := terminalsUIFixture(t)
	a := h.app
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyT)
	h.waitFor("the shortcut opened a terminal", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()
	if len(a.terminals.items) != 1 || a.terminals.items[0].name != "终端 1" {
		t.Fatalf("the shortcut created %+v", a.terminals.items)
	}
	if _, ok := tt.Find("terminal page header"); !ok {
		t.Fatalf("the shortcut did not open the page: %q", tt.Texts())
	}
	if a.draft != "" {
		t.Fatalf("the shortcut typed into the composer: %q", a.draft)
	}

	// The chord still works from inside the terminal: a Command key goes to
	// the app's shortcuts before the program, and the second terminal opens
	// its own page while the first keeps running.
	first := a.terminals.selected
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyT)
	h.waitFor("the second shortcut terminal is live", func() bool {
		item := a.terminals.selected
		return item != nil && item != first && item.phase == shellLive
	})
	if len(a.terminals.items) != 2 || first.phase != shellLive {
		t.Fatalf("the chord from inside the terminal left %d rows, first=%+v", len(a.terminals.items), first)
	}
}

func TestTerminalCardSwitchAndReopen(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyT)
	h.waitFor("first terminal", func() bool { return selectedPhase(a) == shellLive })
	first := a.terminals.selected
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v, visible %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("close chat tools")
	if _, open := tt.Find("chat tools"); open {
		t.Fatal("terminal card stayed open")
	}
	click("chat git toggle")
	if _, ok := tt.Find("terminal page name " + first.name); !ok {
		t.Fatalf("terminal button did not restore the session: %q", tt.Texts())
	}
	requireFocused(t, tt, "Shell terminal", "reopening the card")
	a.machines = []Machine{{Name: "box", State: "connected"}}
	click("new terminal")
	click("terminal host box")
	h.waitFor("second terminal", func() bool { return selectedPhase(a) == shellLive && a.terminals.selected != first })
	tt.Frame()
	if !tt.HasText("box") {
		t.Fatalf("remote terminal did not identify its host: %q", tt.Texts())
	}
	click("switch terminal")
	click(first.name)
	h.waitFor("first terminal restored", func() bool { return a.terminals.selected == first && first.conn != nil && first.phase == shellLive })
	tt.Frame()
	requireFocused(t, tt, "Shell terminal", "switching terminals")
	tt.Type("pwd")
	if got := first.screen.(*keyScreen).text(); got != "pwd" {
		t.Fatalf("switched terminal received %q", got)
	}
	if _, ok := tt.Find("terminal actions"); !ok || len(a.terminals.items) != 2 {
		t.Fatalf("switching lost the session controls or created another terminal: %q", tt.Texts())
	}
}

// TestExitedTerminalLeavesTheSwitcherAndClosesWithoutKilling: a session that
// ended is not offered as one to switch to, and closing its record forgets it
// instead of ending a program.
func TestExitedTerminalLeavesTheSwitcherAndClosesWithoutKilling(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	running := openTerminal(t, h)
	finished := openTerminal(t, h)
	code := int32(0)
	h.connFor(finished.address).end(&hc.AttachCloseError{Reason: "exit", ExitCode: &code})
	h.waitFor("the terminal to exit", func() bool { return finished.phase == shellExited })

	if sessions := a.terminalSessions(); len(sessions) != 1 || sessions[0] != running {
		t.Fatalf("the switcher offers exited sessions: %+v", sessions)
	}
	a.leaveTerminalPage()
	a.publishUI()
	tt.Frame()
	if err := tt.Click("close terminal " + terminalRowKey(finished)); err != nil {
		t.Fatalf("the finished terminal has no close control: %v, visible %q", err, tt.Texts())
	}
	tt.Frame()
	if a.terminalInList(finished) {
		t.Fatal("the closed terminal stayed in the list")
	}
	if _, kills, rms, _ := h.runner.snapshot(); len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("closing an exited terminal ended a program: kills %v rms %v", kills, rms)
	}
	if !a.terminalsView().closed[finished.address] {
		t.Fatal("the closed address can be adopted again from hc")
	}
}

// TestTerminalRowsFollowHCRemoval: a terminal hc no longer has leaves the
// list instead of staying as a dead row.
func TestTerminalRowsFollowHCRemoval(t *testing.T) {
	h, _ := terminalsUIFixture(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/w", "live"),
		terminalWithLabels("t6", "终端 2", "/w", "live"),
	}})
	if len(a.terminals.items) != 2 {
		t.Fatalf("adopted %d rows", len(a.terminals.items))
	}
	removed := terminalWithLabels("t5", "终端 1", "/w", "removed")
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{
		removed,
		terminalWithLabels("t6", "终端 2", "/w", "live"),
	}})
	if len(a.terminals.items) != 1 || a.terminalByAddress("t6") == nil {
		t.Fatalf("a removed terminal stayed: %+v", a.terminals.items)
	}
}

func terminalsFocusFixture(t *testing.T) (*shellHarness, *ui.Tester) {
	t.Helper()
	h, tt := terminalsUIFixture(t)
	h.app.shell.newTerm = func(io.ReadWriteCloser, bool) (terminalScreen, error) {
		return newKeyScreen("Shell terminal"), nil
	}
	return h, tt
}
