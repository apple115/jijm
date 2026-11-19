package app

import (
	"testing"

	"jijm/internal/hc"
)

// The reviewer's findings, one test each. They are the evidence for the fix
// pass on 1ab0a7a: every one of them failed before its fix.

// TestTerminalLeftDuringStartKeepsRunning is F1: leaving the page while a
// terminal is starting closes no program; the row lands live with its address
// and selecting it again attaches that same terminal.
func TestTerminalLeftDuringStartKeepsRunning(t *testing.T) {
	t.Run("during run", func(t *testing.T) {
		h := newShellHarness(t)
		release := h.blockRuns()
		a := h.app
		a.cwd = "/w"
		a.newTerminalFromSidebar()
		item := a.terminals.selected
		h.waitRunEntered()

		a.leaveTerminalPage()
		release()

		h.waitFor("the started terminal is live", func() bool {
			return item.phase == shellLive && item.address == "t41" && item.start == nil
		})
		if _, kills, rms, _ := h.runner.snapshot(); len(kills) != 0 || len(rms) != 0 {
			t.Fatalf("leaving the page ended the program: kills %v rms %v", kills, rms)
		}

		a.selectTerminal(item)
		h.waitFor("the row attaches its own terminal", func() bool {
			return item.phase == shellLive && item.conn != nil
		})
		if got := h.runner.getCalls(); len(got) != 1 || got[0] != "t41" {
			t.Fatalf("liveness checks %v, want one for t41", got)
		}
		if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
			t.Fatalf("selecting started another Run: %d", len(specs))
		}
	})

	t.Run("during attach", func(t *testing.T) {
		h := newShellHarness(t)
		release := h.blockAttach()
		a := h.app
		a.cwd = "/w"
		a.newTerminalFromSidebar()
		item := a.terminals.selected
		h.waitAttachEntered()

		a.leaveTerminalPage()
		release()

		h.waitFor("the started terminal is live without a stream", func() bool {
			return item.phase == shellLive && item.address == "t41"
		})
		if _, kills, rms, _ := h.runner.snapshot(); len(kills) != 0 || len(rms) != 0 {
			t.Fatalf("leaving the page ended the program: kills %v rms %v", kills, rms)
		}
		if item.conn != nil {
			t.Fatal("a stream stayed open for a terminal whose page is closed")
		}

		a.selectTerminal(item)
		h.waitFor("the row attaches its own terminal", func() bool {
			return item.phase == shellLive && item.conn != nil
		})
	})
}

// TestTerminalRowsFollowTheLiveProjection is F2: a terminal the daemon no
// longer lists leaves the sidebar, and a selected one returns the page to the
// chat. The snapshot is hc's real shape: the removed terminal is simply gone.
func TestTerminalRowsFollowTheLiveProjection(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/w", "live"),
		terminalWithLabels("t6", "终端 2", "/w", "live"),
	}})
	gone := a.terminalByAddress("t5")
	if gone == nil {
		t.Fatal("the fixture never adopted t5")
	}
	a.selectTerminal(gone)
	h.waitFor("the selected terminal is attached", func() bool { return gone.phase == shellLive })
	itemsBefore := len(a.terminals.items)

	// The daemon restarted or the terminal was removed elsewhere: its record
	// is no longer in the projection at all.
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{
		terminalWithLabels("t6", "终端 2", "/w", "live"),
	}})

	if len(a.terminals.items) != itemsBefore-1 || a.terminalByAddress("t5") != nil {
		t.Fatalf("the removed terminal stayed: %+v", a.terminals.items)
	}
	if a.terminals.selected != nil {
		t.Fatalf("the removed terminal kept its page open: %+v", a.terminals.selected)
	}
	if a.terminalByAddress("t6") == nil {
		t.Fatal("a live sibling was dropped with it")
	}
	// A terminal that has not appeared in any projection yet is never dropped
	// by absence alone.
	a.applySnapshot(hc.Snapshot{Seq: 3, Terminals: nil})
	if len(a.terminals.items) != 0 {
		t.Fatalf("the cleared projection left %d rows", len(a.terminals.items))
	}
}

// TestTerminalRestartSurvivesLeavingThePage is F3: a restart in progress is
// not cancelled by navigating away; the old terminal is ended and a new Run
// starts, and the row ends live.
func TestTerminalRestartSurvivesLeavingThePage(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	item := openTerminal(t, h)
	oldAddress := item.address

	release := h.blockKills()
	a.restartShell(item)
	h.waitKillEntered()
	a.leaveTerminalPage()
	release()

	h.waitFor("the restart produced a new Run", func() bool {
		_, _, _, specs := h.runner.snapshot()
		return len(specs) == 2
	})
	h.waitFor("the restarted row is live", func() bool {
		return item.phase == shellLive && item.address != oldAddress && item.address != ""
	})
	_, kills, rms, _ := h.runner.snapshot()
	if !hasCall(kills, oldAddress) || !hasCall(rms, oldAddress) {
		t.Fatalf("the old terminal was not ended: kills %v rms %v", kills, rms)
	}
}

// TestTerminalStartingRowIsNotAdoptedTwice is F4: the address a Run just
// returned belongs to the row that is still starting, so a created event
// cannot insert a second row for it.
func TestTerminalStartingRowIsNotAdoptedTwice(t *testing.T) {
	h := newShellHarness(t)
	release := h.blockAttach()
	a := h.app
	a.cwd = "/w"
	a.newTerminalFromSidebar()
	item := a.terminals.selected
	h.waitAttachEntered()

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t41", item.label, "/w", "live"),
	}})
	if len(a.terminals.items) != 1 {
		t.Fatalf("the starting terminal was adopted twice: %+v", a.terminals.items)
	}

	release()
	h.waitFor("the terminal is live", func() bool { return item.phase == shellLive })
	if len(a.terminals.items) != 1 || a.terminals.items[0] != item {
		t.Fatalf("the finished start left %d rows", len(a.terminals.items))
	}
}

// TestTerminalCloseWhileStartingUnselectedEndsIt is F5: closing a row whose
// Run is still in flight ends the terminal once hc answers, even when another
// terminal was on view.
func TestTerminalCloseWhileStartingUnselectedEndsIt(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	other := openTerminal(t, h) // live, t41
	release := h.blockRuns()
	a.newTerminalFromSidebar()
	closing := a.terminals.selected
	h.waitRunEntered()

	// Another terminal is on view; the closing row never had an address.
	a.selectTerminal(other)
	a.closeShell(closing)
	if len(a.terminals.items) != 1 || a.terminals.items[0] != other {
		t.Fatalf("close left %d rows", len(a.terminals.items))
	}
	release()

	h.waitFor("the closed start is ended", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t42") && hasCall(rms, "t42")
	})
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t42", closing.label, "/w", "live"),
	}})
	if a.terminalByAddress("t42") != nil {
		t.Fatal("the closed terminal came back on the next projection")
	}
}

// TestSelectingTheSelectedTerminalKeepsItsStream is F7's second half: clicking
// the row that is already on view focuses it instead of tearing down a healthy
// stream and reattaching it.
func TestSelectingTheSelectedTerminalKeepsItsStream(t *testing.T) {
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	conn := item.conn
	attaches := len(h.attachCalls())

	a.selectTerminal(item)
	a.selectTerminal(item)
	if item.conn != conn {
		t.Fatal("re-selecting the open terminal replaced its stream")
	}
	if got := len(h.attachCalls()); got != attaches {
		t.Fatalf("re-selecting attached again: %d calls", got)
	}
	if got := h.runner.getCalls(); len(got) != 0 {
		t.Fatalf("re-selecting asked hc about the terminal: %v", got)
	}
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("re-selecting started another Run: %d", len(specs))
	}
}

// TestMobileShellStartKeepsALiveTerminal is F7: the phone's Start and Restart
// reuse the row already on view instead of replacing a healthy stream or
// stacking new terminals on the desktop.
func TestMobileShellStartKeepsALiveTerminal(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	item := a.terminals.selected
	conn := item.conn
	attaches := len(h.attachCalls())

	if err := a.ShellStart(); err != nil {
		t.Fatalf("second ShellStart: %v", err)
	}
	if item.conn != conn || len(h.attachCalls()) != attaches {
		t.Fatal("a live Start tore down the stream")
	}
	if len(a.terminals.items) != 1 {
		t.Fatalf("a live Start added rows: %d", len(a.terminals.items))
	}

	// With no selection, Start adopts an existing row instead of creating one.
	a.leaveTerminalPage()
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart with no selection: %v", err)
	}
	if a.terminals.selected != item {
		t.Fatalf("Start created or picked another row: %+v", a.terminals.selected)
	}
	if len(a.terminals.items) != 1 {
		t.Fatalf("Start with no selection added rows: %d", len(a.terminals.items))
	}
	h.waitFor("the reused row is attached", func() bool { return item.phase == shellLive && item.conn != nil })
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("the phone started another Run: %d", len(specs))
	}
}

// TestMobileShellRestartReusesTheOnlyRow is F7's other half: Restart with no
// selection restarts an existing terminal rather than creating a second one.
func TestMobileShellRestartReusesTheOnlyRow(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	item := a.terminals.selected
	oldAddress := item.address
	a.leaveTerminalPage()

	if err := a.ShellRestart(); err != nil {
		t.Fatalf("ShellRestart: %v", err)
	}
	h.waitFor("the only row restarts", func() bool {
		return selectedPhase(a) == shellLive && item.address != oldAddress && item.address != ""
	})
	if len(a.terminals.items) != 1 {
		t.Fatalf("Restart added rows: %d", len(a.terminals.items))
	}
	_, kills, _, _ := h.runner.snapshot()
	if !hasCall(kills, oldAddress) {
		t.Fatalf("the old terminal was not restarted: kills %v", kills)
	}
}

// TestChatReconcileKeepsTheTerminalPage is F8: a background reload of the
// active chat is not a navigation, so it leaves the terminal page and the
// keyboard where they are.
func TestChatReconcileKeepsTheTerminalPage(t *testing.T) {
	h, _ := terminalsUIFixture(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	conn := item.conn
	attaches := len(h.attachCalls())
	a.terminals.restoreComposer = false

	a.loadActiveMirror(a.active())

	if a.terminals.selected != item {
		t.Fatal("a chat reconcile closed the terminal page")
	}
	if a.terminals.restoreComposer {
		t.Fatal("a chat reconcile asked the composer for the keyboard")
	}
	if item.conn != conn || len(h.attachCalls()) != attaches {
		t.Fatal("a chat reconcile replaced the terminal's stream")
	}
}

// TestSidebarTerminalsKeepRowsWhileHCOffline is F9: an hc outage disables the
// + control and says so, but the rows stay with their last known state.
func TestSidebarTerminalsKeepRowsWhileHCOffline(t *testing.T) {
	h, tt := terminalsUIFixture(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/w", "live"),
		terminalWithLabels("studio/t6", "构建", "/w", "live"),
	}})
	a.shell.rpc = nil
	a.hc = nil
	a.conn = hc.ConnStatus{}
	tt.Frame()

	for _, label := range []string{"sidebar terminal 终端 1", "sidebar terminal 构建"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("hc offline hid %q: %q", label, tt.Texts())
		}
	}
	if !tt.HasText("hc 未连接") {
		t.Fatalf("the section does not say hc is offline: %q", tt.Texts())
	}
	if err := tt.Click("new terminal"); err == nil {
		if got := len(a.terminals.items); got != 2 {
			t.Fatalf("the disabled + control started a terminal: %d rows", got)
		}
	}
	tt.Frame()
	if _, ok := tt.Find("new terminal"); !ok {
		t.Fatalf("the + control is missing: %q", tt.Texts())
	}
}

// TestRenameSurvivesRestart is F10: a rename belongs to the label, not to one
// hc address, so a restart keeps the name and records it for the new address.
func TestRenameSurvivesRestart(t *testing.T) {
	settingsFile(t)
	h := newShellHarness(t)
	a := h.app
	a.cwd = "/w"
	item := openTerminal(t, h)
	oldAddress := item.address
	if !a.renameTerminal(item.key(), "构建") {
		t.Fatal("rename was refused")
	}

	a.restartShell(item)
	h.waitFor("the restarted terminal is live", func() bool {
		return item.phase == shellLive && item.address != oldAddress && item.address != ""
	})
	if item.name != "构建" {
		t.Fatalf("the restart lost the name: %q", item.name)
	}
	rec, ok := a.cfg.TerminalNames[item.address]
	if !ok || rec.Name != "构建" || rec.Label != "终端 1" {
		t.Fatalf("the new address has no name record: %+v", a.cfg.TerminalNames)
	}
}
