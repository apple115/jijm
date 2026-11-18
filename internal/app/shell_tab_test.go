package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The chat header's two peer tabs. Their button labels carry the active
// state, because that is the one channel a headless Tester can observe, and
// their visible text is the click target.
const (
	chatTabLabel  = "chat tab"
	localTabLabel = "local terminal tab"
	// shellTabSurface is the expanded terminal's container.
	shellTabSurface = "local terminal"
	shellTabStatus  = "local terminal status"
	shellTabCwd     = "local terminal cwd"
)

// shellTabFixture is one local chat with a project and one working run, so
// the header has both a title and right actions to keep, and the inspector
// has a worker terminal to offer.
func shellTabFixture(t *testing.T) (*shellHarness, *ui.Tester) {
	t.Helper()
	h := newShellHarness(t)
	a := h.app
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	a.active().meta.ProjectID = "p1"
	a.selectedProjectID = "p1"
	a.runs = []Run{{ID: "r1", Terminal: "t7", State: "working", Project: "p1", ChatID: a.activeChatID}}
	return h, ui.NewTester(a.View, 1100, 720)
}

// tabLabel is the label the header tab carries in one state.
func tabLabel(label string, active bool) string {
	if active {
		return label + " active"
	}
	return label + " idle"
}

// headerTabs counts the tabs the header draws and the active ones among
// them, so a missing, duplicated or double-active tab cannot pass.
func headerTabs(tt *ui.Tester) (tabs, active int) {
	for _, text := range tt.Texts() {
		if text == chatTabLabel || text == localTabLabel {
			tabs++
			continue
		}
		if text == tabLabel(chatTabLabel, true) || text == tabLabel(localTabLabel, true) ||
			text == tabLabel(chatTabLabel, false) || text == tabLabel(localTabLabel, false) {
			tabs++
			if strings.HasSuffix(text, " active") {
				active++
			}
		}
	}
	return tabs, active
}

// requireHeaderTabs asserts the two-tab model in one state: both present,
// the active one on the side of the surface that is rendered.
func requireHeaderTabs(t *testing.T, tt *ui.Tester, terminal bool) {
	t.Helper()
	tabs, active := headerTabs(tt)
	if tabs != 2 || active != 1 {
		t.Fatalf("header tabs = %d with %d active, want 2 with 1: %q", tabs, active, tt.Texts())
	}
	for _, want := range []struct {
		label  string
		active bool
	}{
		{chatTabLabel, !terminal},
		{localTabLabel, terminal},
	} {
		if _, ok := tt.Find(tabLabel(want.label, want.active)); !ok {
			t.Fatalf("%s is not %v: %q", want.label, want.active, tt.Texts())
		}
		if _, ok := tt.Find(tabLabel(want.label, !want.active)); ok {
			t.Fatalf("%s is also %v: %q", want.label, !want.active, tt.Texts())
		}
	}
}

// expandShellTab clicks 本地 and waits for its shell.
func expandShellTab(t *testing.T, h *shellHarness, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("本地"); err != nil {
		t.Fatalf("click the 本地 tab: %v", err)
	}
	h.waitFor("the local shell is live", func() bool { return h.app.shell.phase == shellLive })
	tt.Frame()
}

// collapseShellTab clicks 对话.
func collapseShellTab(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if err := tt.Click("对话"); err != nil {
		t.Fatalf("click the 对话 tab: %v", err)
	}
	tt.Frame()
}

// TestChatHeaderHoldsTwoPeerTabs pins the header composition: the title,
// its divider, the 对话 and 本地 peers, then the existing actions, all in
// the same 42 DIP band.
func TestChatHeaderHoldsTwoPeerTabs(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	tt.Frame()

	header, ok := tt.Find("chat header")
	if !ok || header.H != chatHeaderHeight || chatHeaderHeight != 42 {
		t.Fatalf("chat header = %+v, want 42 high: %q", header, tt.Texts())
	}
	requireHeaderTabs(t, tt, false)
	chatTab, ok := tt.Find("对话")
	if !ok {
		t.Fatalf("the 对话 tab is missing: %q", tt.Texts())
	}
	localTab, ok := tt.Find("本地")
	if !ok {
		t.Fatalf("the 本地 tab is missing: %q", tt.Texts())
	}
	for _, tab := range []ui.Rect{chatTab, localTab} {
		if tab.Y < header.Y || tab.Y+tab.H > header.Y+header.H+0.01 {
			t.Fatalf("tab %+v leaves the %v header %+v", tab, chatHeaderHeight, header)
		}
	}
	if chatTab.X+chatTab.W > localTab.X+0.01 {
		t.Fatalf("对话 is not the first tab: chat=%+v local=%+v", chatTab, localTab)
	}
	title, ok := tt.Find(a.active().meta.Title)
	if !ok || title.X+title.W > chatTab.X+0.01 {
		t.Fatalf("tabs at %.1f are not after the title %+v: %q", chatTab.X, title, tt.Texts())
	}
	// Worker terminals stay out of the header.
	if _, ok := tt.Find("terminal run picker"); ok {
		t.Fatalf("a worker terminal tab reached the header: %q", tt.Texts())
	}
	for _, action := range []string{"toggle inspector", "restart orchestrator", "settings", "new worker"} {
		if _, ok := tt.Find(action); !ok {
			t.Fatalf("the header lost its %q action: %q", action, tt.Texts())
		}
	}
}

// TestLocalTabFillsTheChatColumn: expanding replaces the messages,
// composer, worker line, entry and drawer with the full-width terminal.
func TestLocalTabFillsTheChatColumn(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	expandShellTab(t, h, tt)

	requireHeaderTabs(t, tt, true)
	surface, ok := tt.Find(shellTabSurface)
	if !ok {
		t.Fatalf("the expanded terminal is missing: %q", tt.Texts())
	}
	pane, _ := tt.Find("chat pane")
	header, _ := tt.Find("chat header")
	if surface.X < pane.X-1 || surface.X+surface.W > pane.X+pane.W+1 {
		t.Fatalf("terminal %+v does not fill the chat pane %+v", surface, pane)
	}
	if surface.Y < header.Y+header.H-1 || surface.H < 720-header.H-1 {
		t.Fatalf("terminal %+v does not fill below the header %+v", surface, header)
	}
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("the inspector stayed open beside the terminal: %q", tt.Texts())
	}
	for _, gone := range []string{"chat messages", "composer", "worker line", "open shell", "personal shell drawer"} {
		if _, ok := tt.Find(gone); ok {
			t.Fatalf("the expanded terminal still draws %q: %q", gone, tt.Texts())
		}
	}
	// cwd, connection and restart stay reachable in the slim bar.
	if _, ok := tt.Find(shellTabCwd); !ok {
		t.Fatalf("the terminal does not name its cwd: %q", tt.Texts())
	}
	if !tt.HasText("/code/jijm") || !tt.HasText("本地 · ") || !tt.HasText("已连接") {
		t.Fatalf("the status bar is missing cwd or 本地 · cols×rows · 已连接: %q", tt.Texts())
	}
	if _, ok := tt.Find(shellTabStatus); !ok {
		t.Fatalf("the terminal has no connection status: %q", tt.Texts())
	}
	for _, action := range []string{"restart shell", "close shell"} {
		if _, ok := tt.Find(action); !ok {
			t.Fatalf("the expanded terminal lost %q: %q", action, tt.Texts())
		}
	}
	if a.shell.address == "" || a.shell.phase != shellLive {
		t.Fatalf("the tab did not start the shell: address=%q phase=%d", a.shell.address, a.shell.phase)
	}
}

// TestChatTabCollapsesBackToTheChat: 对话 returns the conversation and the
// ⌄ control does the same, neither ending the shell.
func TestChatTabCollapsesBackToTheChat(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	expandShellTab(t, h, tt)
	address := a.shell.address

	collapseShellTab(t, tt)
	requireHeaderTabs(t, tt, false)
	if a.shell.open || a.shell.expanded {
		t.Fatal("the 对话 tab did not collapse the terminal")
	}
	if _, ok := tt.Find(shellTabSurface); ok {
		t.Fatalf("the terminal is still drawn: %q", tt.Texts())
	}
	for _, want := range []string{"chat messages", "composer", "worker line"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("collapsing did not restore %q: %q", want, tt.Texts())
		}
	}
	// The local composer row and drawer are gone for good; the header tab is
	// the only local shell entry.
	for _, gone := range []string{"open shell", "personal shell drawer"} {
		if _, ok := tt.Find(gone); ok {
			t.Fatalf("a local chat still draws %q: %q", gone, tt.Texts())
		}
	}
	if a.shell.address != address || a.shell.phase != shellLive {
		t.Fatalf("collapsing ended the shell: address=%q phase=%d", a.shell.address, a.shell.phase)
	}

	expandShellTab(t, h, tt)
	if err := tt.Click("close shell"); err != nil {
		t.Fatalf("the ⌄ control: %v", err)
	}
	tt.Frame()
	requireHeaderTabs(t, tt, false)
	if a.shell.open || a.shell.expanded {
		t.Fatal("the ⌄ control did not collapse the terminal")
	}
	if _, ok := tt.Find("composer"); !ok {
		t.Fatalf("the ⌄ control did not restore the conversation: %q", tt.Texts())
	}
	if a.shell.address != address || a.shell.phase != shellLive {
		t.Fatalf("the ⌄ control ended the shell: address=%q phase=%d", a.shell.address, a.shell.phase)
	}
}

// TestActiveHeaderTabIsANoOp: neither an active 对话 nor an active 本地
// toggles anything off; only the other tab or ⌄ leaves the surface.
func TestActiveHeaderTabIsANoOp(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app

	// 对话 is already active: clicking it keeps the conversation and starts
	// nothing.
	if err := tt.Click("对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.shell.open || a.shell.expanded {
		t.Fatal("clicking the active 对话 tab opened the terminal")
	}
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 0 {
		t.Fatalf("clicking the active 对话 tab started a shell: %d runs", len(specs))
	}
	requireHeaderTabs(t, tt, false)

	expandShellTab(t, h, tt)
	address := a.shell.address
	if err := tt.Click("本地"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.shell.open || !a.shell.expanded {
		t.Fatal("clicking the active 本地 tab collapsed the terminal")
	}
	if _, ok := tt.Find(shellTabSurface); !ok {
		t.Fatalf("the active 本地 tab hid its own surface: %q", tt.Texts())
	}
	if a.shell.address != address {
		t.Fatalf("clicking the active 本地 tab replaced the shell: %q", a.shell.address)
	}
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("clicking the active 本地 tab restarted the shell: %d runs", len(specs))
	}
	requireHeaderTabs(t, tt, true)
}

// TestHeaderTabStateMatchesTheSurface is the guard against a tab and the
// content below it disagreeing: exactly one tab is active in every state,
// and its side is the surface drawn.
func TestHeaderTabStateMatchesTheSurface(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	check := func(when string) {
		t.Helper()
		terminalOpen := a.shellTabOpen()
		requireHeaderTabs(t, tt, terminalOpen)
		_, surface := tt.Find(shellTabSurface)
		if surface != terminalOpen {
			t.Fatalf("%s: terminal surface drawn=%v but 本地 active=%v", when, surface, terminalOpen)
		}
		_, composer := tt.Find("composer")
		if composer == terminalOpen {
			t.Fatalf("%s: composer drawn=%v with 本地 active=%v", when, composer, terminalOpen)
		}
		_, messages := tt.Find("chat messages")
		if messages == terminalOpen {
			t.Fatalf("%s: messages drawn=%v with 本地 active=%v", when, messages, terminalOpen)
		}
	}
	tt.Frame()
	check("collapsed")
	if err := tt.Click("对话"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	check("after clicking the active 对话 tab")
	expandShellTab(t, h, tt)
	check("expanded")
	if err := tt.Click("本地"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	check("after clicking the active 本地 tab")
	collapseShellTab(t, tt)
	check("after 对话")
	expandShellTab(t, h, tt)
	if err := tt.Click("close shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	check("after ⌄")
}

// TestHeaderTabsHideAndRestoreTheInspector: expanding hides the column
// without forgetting whether it was open.
func TestHeaderTabsHideAndRestoreTheInspector(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	a.git.open, a.inspector.tab = true, inspectorFiles
	tt.Frame()
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("fixture inspector is not open: %q", tt.Texts())
	}
	expandShellTab(t, h, tt)
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("the inspector stayed open beside the terminal: %q", tt.Texts())
	}
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatalf("expanding forgot the inspector: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	collapseShellTab(t, tt)
	if _, ok := tt.Find("inspector pane"); !ok {
		t.Fatalf("collapsing did not restore the inspector: %q", tt.Texts())
	}
	if !a.git.open || a.inspector.tab != inspectorFiles {
		t.Fatalf("collapsing changed the inspector: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
}

// TestHeaderTabsKeepAClosedInspectorClosed is the other half of the
// previous test.
func TestHeaderTabsKeepAClosedInspectorClosed(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	a.git.open = false
	tt.Frame()
	expandShellTab(t, h, tt)
	collapseShellTab(t, tt)
	if a.git.open {
		t.Fatal("collapsing opened an inspector that was closed")
	}
	if _, ok := tt.Find("inspector pane"); ok {
		t.Fatalf("a closed inspector appeared: %q", tt.Texts())
	}
}

// TestHeaderTabsFollowChatSwitch: switching chats moves the expanded
// terminal to the new chat's own scope instead of leaving the old target on
// screen, and 本地 stays the active tab.
func TestHeaderTabsFollowChatSwitch(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	a.git.open = false
	a.projects = []Project{
		{ID: "p1", Name: "first", Path: "/proj/first"},
		{ID: "p2", Name: "second", Path: "/proj/second"},
	}
	a.selectedProjectID = "p1"
	first := a.active()
	first.meta.ProjectID = "p1"
	second := newChatState("Second conversation", "p2")
	a.chats = append(a.chats, second)
	tt.Frame()

	expandShellTab(t, h, tt)
	if a.shell.cwd != "/proj/first" {
		t.Fatalf("first scope cwd = %q", a.shell.cwd)
	}
	firstAddress := a.shell.address
	if !tt.HasText("/proj/first") {
		t.Fatalf("the first scope is not shown: %q", tt.Texts())
	}

	a.selectChat(second.meta.ID)
	h.waitFor("the second scope is live", func() bool {
		return a.shell.phase == shellLive && a.shell.cwd == "/proj/second"
	})
	tt.Frame()
	requireHeaderTabs(t, tt, true)
	if !tt.HasText("/proj/second") || tt.HasText("/proj/first") {
		t.Fatalf("the expanded terminal shows a stale scope: %q", tt.Texts())
	}
	if a.shell.address == firstAddress {
		t.Fatal("the new chat reused the previous scope's terminal")
	}
	if !a.shell.open || !a.shell.expanded {
		t.Fatal("the tab collapsed on a local chat switch")
	}
	parked := false
	for _, scope := range a.shell.parked {
		if scope.address == firstAddress {
			parked = true
		}
	}
	if !parked {
		t.Fatalf("the first scope was not parked: %+v", a.shell.parked)
	}
}

// TestHeaderTabsCollapseOnARemoteChat: a remote chat has neither tab, so an
// expanded terminal must not leave this machine's shell on screen.
func TestHeaderTabsCollapseOnARemoteChat(t *testing.T) {
	h, tt := shellTabFixture(t)
	a := h.app
	remote := newChatState("Remote conversation", "")
	remote.meta.HostID, remote.meta.Host = "host-1", "studio"
	a.chats = append(a.chats, remote)
	expandShellTab(t, h, tt)

	a.selectChat(remote.meta.ID)
	tt.Frame()
	if a.shell.open || a.shell.expanded {
		t.Fatal("a remote chat kept the local terminal expanded")
	}
	if _, ok := tt.Find("chat header tabs"); ok {
		t.Fatalf("a remote chat shows the local header tabs: %q", tt.Texts())
	}
	for _, label := range []string{"对话", "本地"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("a remote chat shows the %s tab: %q", label, tt.Texts())
		}
	}
	if _, ok := tt.Find(shellTabSurface); ok {
		t.Fatalf("a remote chat shows the local shell: %q", tt.Texts())
	}
	if _, ok := tt.Find("composer"); !ok {
		t.Fatalf("the remote chat column is not restored: %q", tt.Texts())
	}
}

// TestWorkerTerminalPickerStaysInTheInspector: the worker terminal keeps
// its run picker, and the local tabs never replace it.
func TestWorkerTerminalPickerStaysInTheInspector(t *testing.T) {
	h := newTerminalHarness(t)
	h.withRuns(workingTerminal("t7", "fix", "claude", "run1"))
	a := h.app
	a.git.open, a.inspector.tab = true, inspectorTerminal
	a.shell.rpc = &fakeShellRPC{}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.Frame()
	if _, ok := tt.Find("terminal run picker"); !ok {
		t.Fatalf("the worker terminal picker is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find(shellTabSurface); ok {
		t.Fatalf("the inspector draws the local terminal: %q", tt.Texts())
	}
	requireHeaderTabs(t, tt, false)
	if err := tt.Click("本地"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("terminal run picker"); ok {
		t.Fatalf("the worker picker stayed visible behind the terminal: %q", tt.Texts())
	}
	collapseShellTab(t, tt)
	if _, ok := tt.Find("terminal run picker"); !ok {
		t.Fatalf("collapsing lost the worker terminal picker: %q", tt.Texts())
	}
}

// TestRemoteChatKeepsItsRemoteShellDrawer: a remote chat still offers the
// host shell entry and drawer, with no local tabs.
func TestRemoteChatKeepsItsRemoteShellDrawer(t *testing.T) {
	a := New("")
	chat := a.active()
	chat.meta.HostID, chat.meta.Host = "host-1", "studio"
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("chat header tabs"); ok {
		t.Fatalf("a remote chat shows the local header tabs: %q", tt.Texts())
	}
	if _, ok := tt.Find("open shell"); !ok {
		t.Fatalf("the remote shell entry is missing: %q", tt.Texts())
	}
	if err := tt.Click("open shell"); err != nil {
		t.Fatalf("the remote shell entry is not clickable: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("personal shell drawer"); !ok {
		t.Fatalf("the remote shell drawer did not open: %q", tt.Texts())
	}
	if a.shell.expanded {
		t.Fatal("the remote drawer expanded the local terminal")
	}
}
