package app

import (
	"io"
	"strings"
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
	return h, ui.NewTester(a.View, 1280, 820)
}

// TestSidebarTerminalsEmptyStateStartsOne: an empty section says so, offers
// its one way in, and a new terminal opens its page and its row.
func TestSidebarTerminalsEmptyStateStartsOne(t *testing.T) {
	h, tt := terminalsUIFixture(t)
	a := h.app
	tt.Frame()
	if _, ok := tt.Find("terminals section row"); !ok {
		t.Fatalf("the 终端 section is missing: %q", tt.Texts())
	}
	if !tt.HasText("终端") || !tt.HasText("还没有终端") {
		t.Fatalf("the empty state is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("new terminal"); !ok {
		t.Fatalf("the + control is missing: %q", tt.Texts())
	}

	if err := tt.Click("new terminal empty"); err != nil {
		t.Fatalf("new terminal: %v", err)
	}
	h.waitFor("the terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()

	if _, ok := tt.Find("sidebar terminal 终端 1"); !ok {
		t.Fatalf("the new row is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("terminal page header"); !ok {
		t.Fatalf("the terminal page did not open: %q", tt.Texts())
	}
	if tt.HasText("还没有终端") {
		t.Fatalf("the empty state stayed under a row: %q", tt.Texts())
	}
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 || specs[0].Cwd != "/code/jijm" {
		t.Fatalf("run specs %+v, want the project root", specs)
	}
}

// TestSidebarTerminalsExplainMissingHC: without hc the section says so, its
// + control does nothing, and no row is invented.
func TestSidebarTerminalsExplainMissingHC(t *testing.T) {
	a := New("")
	activeChat(t, a)
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	if !tt.HasText("hc 未连接") {
		t.Fatalf("the section does not name the missing hc: %q", tt.Texts())
	}
	if _, ok := tt.Find("new terminal"); !ok {
		t.Fatalf("the + control is missing: %q", tt.Texts())
	}
	// Clicking the disabled control starts nothing.
	_ = tt.Click("new terminal")
	tt.Frame()
	if len(a.terminals.items) != 0 {
		t.Fatalf("a disabled + control started %d terminals", len(a.terminals.items))
	}
}

// TestSidebarTerminalRowsShowHostAndOpenThePage: a row names the machine of a
// remote terminal, clicking it opens that terminal's page, and choosing the
// chat returns to the conversation without ending the program.
func TestSidebarTerminalRowsShowHostAndOpenThePage(t *testing.T) {
	h, tt := terminalsUIFixture(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/code/jijm", "live"),
		terminalWithLabels("studio/t6", "构建", "/srv/build", "live"),
	}})
	tt.Frame()
	if _, ok := tt.Find("sidebar terminal 终端 1"); !ok {
		t.Fatalf("the local row is missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("sidebar terminal 构建"); !ok {
		t.Fatalf("the remote row is missing: %q", tt.Texts())
	}
	if !tt.HasText("studio") {
		t.Fatalf("the remote row does not name its machine: %q", tt.Texts())
	}

	if err := tt.Click("sidebar terminal 构建"); err != nil {
		t.Fatalf("select the remote terminal: %v", err)
	}
	h.waitFor("the remote terminal is attached", func() bool {
		item := a.terminals.selected
		return item != nil && item.name == "构建" && item.phase == shellLive
	})
	tt.Frame()
	if _, ok := tt.Find("terminal page header"); !ok {
		t.Fatalf("the terminal page did not open: %q", tt.Texts())
	}
	if !tt.HasText("构建") || !tt.HasText("studio") {
		t.Fatalf("the page header lacks the name or the machine: %q", tt.Texts())
	}

	// Choosing the chat returns to its page; the terminal keeps running.
	if err := tt.Click("chat row 侧边栏终端"); err != nil {
		t.Fatalf("select the chat: %v", err)
	}
	tt.Frame()
	if a.terminals.selected != nil {
		t.Fatal("choosing a chat left the terminal page open")
	}
	if _, ok := tt.Find("terminal page"); ok {
		t.Fatalf("the terminal page is still drawn: %q", tt.Texts())
	}
	_, kills, rms, _ := h.runner.snapshot()
	if len(kills) != 0 || len(rms) != 0 {
		t.Fatalf("choosing a chat ended a terminal: kills %v rms %v", kills, rms)
	}
}

// TestSidebarTerminalContextMenuRenamesAndCloses: the row's menu renames
// (kept on this machine) and closes (kill + rm, row gone).
func TestSidebarTerminalContextMenuRenamesAndCloses(t *testing.T) {
	settingsFile(t)
	h, tt := terminalsUIFixture(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/code/jijm", "live"),
	}})
	tt.Frame()

	if err := tt.RightClick("sidebar terminal 终端 1"); err != nil {
		t.Fatal(err)
	}
	menu := tt.Menu()
	for _, want := range []string{"重命名", "重启", "关闭"} {
		found := false
		for _, label := range menu {
			if label == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("the terminal menu lacks %q: %v", want, menu)
		}
	}
	if err := tt.ChooseMenuItem("重命名"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.renameDialog.name = "构建机"
	a.confirmRename()
	tt.Frame()
	if _, ok := tt.Find("sidebar terminal 构建机"); !ok {
		t.Fatalf("the renamed row is missing: %q", tt.Texts())
	}
	if got := a.terminalByAddress("t5").label; got != "终端 1" {
		t.Fatalf("the rename changed the hc label name to %q", got)
	}

	if err := tt.RightClick("sidebar terminal 构建机"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("关闭"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	h.waitFor("the closed terminal is ended", func() bool {
		_, kills, rms, _ := h.runner.snapshot()
		return hasCall(kills, "t5") && hasCall(rms, "t5")
	})
	if _, ok := tt.Find("sidebar terminal 构建机"); ok {
		t.Fatalf("the closed row is still drawn: %q", tt.Texts())
	}
	if !tt.HasText("还没有终端") {
		t.Fatalf("closing the only terminal did not restore the empty state: %q", tt.Texts())
	}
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

// TestTerminalHostPickerAppearsOnlyWithSeveralMachines: one online machine
// starts a terminal directly; two offer the chooser, and the chosen machine is
// what the Run targets.
func TestTerminalHostPickerAppearsOnlyWithSeveralMachines(t *testing.T) {
	h, tt := terminalsUIFixture(t)
	a := h.app
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.machines = []Machine{
		{Name: "local", Local: true, State: "connected"},
		{Name: "buildbox", State: "connected"},
	}
	tt.Frame()
	if err := tt.Click("new terminal"); err != nil {
		t.Fatalf("+ control: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("terminal host chooser"); !ok {
		t.Fatalf("two online machines did not open the chooser: %q", tt.Texts())
	}
	for _, label := range []string{"terminal host 本机", "terminal host buildbox"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("the chooser lacks %q: %q", label, tt.Texts())
		}
	}
	if err := tt.Click("terminal host buildbox"); err != nil {
		t.Fatalf("choose buildbox: %v", err)
	}
	h.waitFor("the terminal is live", func() bool { return selectedPhase(a) == shellLive })
	_, _, _, specs := h.runner.snapshot()
	if len(specs) != 1 || specs[0].On != "buildbox" {
		t.Fatalf("run specs %+v, want the chosen machine", specs)
	}
	if got := a.terminals.items[0].host; got != "buildbox" {
		t.Fatalf("the row names host %q", got)
	}

	// One online machine needs no question.
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: nil})
	a.leaveTerminalPage()
	first := len(a.terminals.items)
	a.machines = []Machine{{Name: "local", Local: true, State: "connected"}}
	tt.Frame()
	if err := tt.Click("new terminal"); err != nil {
		t.Fatalf("+ control: %v", err)
	}
	h.waitFor("the second terminal is live", func() bool { return selectedPhase(a) == shellLive })
	if got := len(a.terminals.items); got != first+1 {
		t.Fatalf("a single machine started %d rows", got-first)
	}
	_, _, _, specs = h.runner.snapshot()
	if specs[len(specs)-1].On != "" {
		t.Fatalf("a single machine started on %q, want this one", specs[len(specs)-1].On)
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

// TestTerminalRowsShowStateWords: the row and the page say live, exited and
// failed, so a terminal's state is readable without opening it.
func TestTerminalRowsShowStateWords(t *testing.T) {
	h, tt := terminalsUIFixture(t)
	a := h.app
	code := int32(0)
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/w", "live"),
		{
			Address:  "t6",
			State:    "finished",
			Labels:   map[string]string{terminalLabel: "1", terminalNameLabel: "终端 2"},
			ExitCode: &code,
		},
	}})
	tt.Frame()
	if !tt.HasText("运行中") || !tt.HasText("已退出") {
		t.Fatalf("the rows do not name their states: %q", tt.Texts())
	}
	texts := strings.Join(tt.Texts(), " ")
	if strings.Contains(texts, "连接失败") {
		t.Fatalf("a clean exit reads as a failure: %q", tt.Texts())
	}
	if got := terminalStatusText(a.terminalByAddress("t6")); got != "已退出 · 退出码 0" {
		t.Fatalf("finished row status = %q", got)
	}
}

// terminalsFocusFixture is terminalsUIFixture with an input-taking screen, so
// a test can see the keyboard land on the page a header control opened.
func terminalsFocusFixture(t *testing.T) (*shellHarness, *ui.Tester) {
	t.Helper()
	h, tt := terminalsUIFixture(t)
	h.app.shell.newTerm = func(io.ReadWriteCloser, bool) (terminalScreen, error) {
		return newKeyScreen("Shell terminal"), nil
	}
	return h, tt
}

// TestInspectorTerminalHeadStartsAPersonalTerminal: with no run to attach, the
// Terminal tab's head still offers a +, and one click opens a personal terminal
// the way ⌘T does: the default machine, no picker, its page in the chat column
// with the keyboard on it.
func TestInspectorTerminalHeadStartsAPersonalTerminal(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	a.inspector.tab = inspectorTerminal
	tt.Frame()
	if _, ok := tt.Find("terminal panel header"); !ok {
		t.Fatalf("the inspector terminal head is missing: %q", tt.Texts())
	}
	if !tt.HasText("选择 run") {
		t.Fatalf("the head does not show its empty run state: %q", tt.Texts())
	}
	if _, ok := tt.Find("new terminal inspector"); !ok {
		t.Fatalf("the head has no new-terminal +: %q", tt.Texts())
	}
	ux2HoverTip(t, tt, "new terminal inspector", "新建终端（⌘T）")

	if err := tt.Click("new terminal inspector"); err != nil {
		t.Fatalf("new terminal inspector: %v", err)
	}
	h.waitFor("the personal terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()

	item := a.terminals.selected
	if item == nil || !a.terminalPageOpen() {
		t.Fatal("the + did not open a terminal page")
	}
	if a.terminals.picker {
		t.Fatal("the head's + opened the host picker")
	}
	if len(a.terminals.items) != 1 {
		t.Fatalf("the + created %d rows, want 1", len(a.terminals.items))
	}
	if item.host != "" {
		t.Fatalf("the + started on %q, want this machine", item.host)
	}
	if item.phase != shellLive || item.conn == nil || item.screen == nil {
		t.Fatalf("the terminal is not live and attached: phase=%d conn=%v screen=%v",
			item.phase, item.conn, item.screen)
	}
	if _, ok := tt.Find("terminal page header"); !ok {
		t.Fatalf("the terminal page is not drawn: %q", tt.Texts())
	}
	requireFocused(t, tt, "Shell terminal", "after the head's + opened the terminal")
	tt.Type("ls")
	screen, _ := item.screen.(*keyScreen)
	if screen == nil || screen.text() != "ls" {
		t.Fatalf("the terminal did not take the keys: %v", screen)
	}
}

// TestInspectorTerminalHeadNewTerminalNeedsHC: without hc the + is disabled,
// says why, and starts nothing.
func TestInspectorTerminalHeadNewTerminalNeedsHC(t *testing.T) {
	a := New("")
	activeChat(t, a)
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	if _, ok := tt.Find("new terminal inspector"); !ok {
		t.Fatalf("the head has no new-terminal +: %q", tt.Texts())
	}
	// A disabled control shows no tip (the sidebar's + behaves the same), so
	// the reason is read from the state the button is built with.
	if available, tip := a.terminalNewButtonState(); available || tip != "hc 未连接，无法新建终端" {
		t.Fatalf("the + state = %v %q, want disabled for a missing hc", available, tip)
	}

	// A disabled control takes no click.
	_ = tt.Click("new terminal inspector")
	tt.Frame()
	if len(a.terminals.items) != 0 || a.terminalPageOpen() {
		t.Fatalf("a disabled + started %d terminals", len(a.terminals.items))
	}
}

// TestSidebarFilterReachesTerminals: Cmd+K narrows the terminal rows by name
// and machine, and says so when nothing matches instead of hiding the section.
func TestSidebarFilterReachesTerminals(t *testing.T) {
	h, tt := terminalsUIFixture(t)
	a := h.app
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		terminalWithLabels("t5", "终端 1", "/w", "live"),
		terminalWithLabels("studio/t6", "构建", "/w", "live"),
	}})
	a.sidebarFilter = "studio"
	tt.Frame()
	if _, ok := tt.Find("sidebar terminal 构建"); !ok {
		t.Fatalf("a machine match hid its row: %q", tt.Texts())
	}
	if _, ok := tt.Find("sidebar terminal 终端 1"); ok {
		t.Fatalf("a non-matching row stayed: %q", tt.Texts())
	}

	a.sidebarFilter = "nothing"
	tt.Frame()
	if !tt.HasText("无匹配终端") {
		t.Fatalf("an empty result does not say so: %q", tt.Texts())
	}
	if _, ok := tt.Find("terminals section row"); !ok {
		t.Fatalf("the section head went away with the filter: %q", tt.Texts())
	}
}
