package app

import (
	"strings"
	"testing"
)

func TestInspectorTerminalHeadNewTerminalShowsInPanel(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	a.inspector.tab = inspectorTerminal
	tt.Frame()
	if !tt.HasText("选择 run") {
		t.Fatalf("the head does not show its empty run state: %q", tt.Texts())
	}
	ux2HoverTip(t, tt, "new terminal inspector", "在面板中新建终端")

	if err := tt.Click("new terminal inspector"); err != nil {
		t.Fatalf("new terminal inspector: %v", err)
	}
	h.waitFor("the panel terminal is live", func() bool {
		return len(a.terminals.items) == 1 && a.terminals.items[0].phase == shellLive
	})
	tt.Frame()

	item := a.terminals.items[0]
	if a.terminalPageOpen() || a.terminals.selected != nil {
		t.Fatal("the + opened a terminal page over the chat")
	}
	if _, ok := tt.Find("terminal page header"); ok {
		t.Fatalf("the terminal page is drawn over the chat: %q", tt.Texts())
	}
	if len(a.terminals.items) != 1 {
		t.Fatalf("the + created %d rows, want 1", len(a.terminals.items))
	}
	if item.host != "" {
		t.Fatalf("the + started on %q, want this machine", item.host)
	}
	if item.conn == nil || item.screen == nil {
		t.Fatalf("the panel terminal is not attached: conn=%v screen=%v", item.conn, item.screen)
	}
	if a.terminals.picker {
		t.Fatal("the head's + opened the host picker")
	}
	if a.terminals.panel != item {
		t.Fatal("the panel does not own the terminal it created")
	}
	if !tt.HasText(item.name) {
		t.Fatalf("the panel head does not name the personal terminal: %q", tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), " "), "选择 run") {
		t.Fatalf("the personal mode still shows the run placeholder: %q", tt.Texts())
	}
	if _, ok := tt.Find("sidebar terminal " + item.name); !ok {
		t.Fatalf("the sidebar has no row for %q: %q", item.name, tt.Texts())
	}
	if _, ok := tt.Find("composer"); !ok {
		t.Fatalf("the chat column was replaced: %q", tt.Texts())
	}
	requireFocused(t, tt, "Shell terminal", "after the panel's + opened the terminal")
	tt.Type("ls")
	screen, _ := item.screen.(*keyScreen)
	if screen == nil || screen.text() != "ls" {
		t.Fatalf("the panel terminal did not take the keys: %v", screen)
	}
}

func TestInspectorTerminalPanelPersonalRunPickerReturnsToRun(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	a.inspector.tab = inspectorTerminal
	a.runs = []Run{{
		ID: "r1", ChatID: a.activeChatID, Terminal: "r1/t1", Name: "修复登录", State: "live",
	}}
	tt.Frame()
	if err := tt.Click("new terminal inspector"); err != nil {
		t.Fatalf("new terminal inspector: %v", err)
	}
	h.waitFor("the panel terminal is live", func() bool {
		return len(a.terminals.items) == 1 && a.terminals.items[0].phase == shellLive
	})
	tt.Frame()
	item := a.terminals.items[0]
	if err := tt.Click("terminal personal picker"); err != nil {
		t.Fatalf("terminal personal picker: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("select terminal r1"); !ok {
		t.Fatalf("the panel picker does not offer the chat's run: %q", tt.Texts())
	}
	if err := tt.Click("select terminal r1"); err != nil {
		t.Fatalf("select terminal r1: %v", err)
	}
	tt.Frame()
	if a.terminalPageOpen() || a.terminals.selected != nil {
		t.Fatal("choosing a run opened the terminal page")
	}
	if a.terminals.panel != nil {
		t.Fatal("choosing a run kept the panel in personal mode")
	}
	if a.terminal.runID != "r1" {
		t.Fatalf("the panel follows run %q, want r1", a.terminal.runID)
	}
	if a.terminalPageOpen() {
		t.Fatal("choosing a run opened a terminal page")
	}
	if !tt.HasText("修复登录") {
		t.Fatalf("the run picker does not show the chosen run: %q", tt.Texts())
	}
	if item.conn != nil {
		t.Fatal("the personal terminal stayed attached behind the run panel")
	}
}

func TestInspectorTerminalPanelPersonalRefreshAndClose(t *testing.T) {
	h, tt := terminalsFocusFixture(t)
	a := h.app
	a.inspector.tab = inspectorTerminal
	tt.Frame()
	if err := tt.Click("new terminal inspector"); err != nil {
		t.Fatalf("new terminal inspector: %v", err)
	}
	h.waitFor("the panel terminal is live", func() bool {
		return len(a.terminals.items) == 1 && a.terminals.items[0].phase == shellLive
	})
	tt.Frame()
	item := a.terminals.items[0]
	first := item.conn

	if err := tt.Click("lock terminal"); err != nil {
		t.Fatalf("lock terminal: %v", err)
	}
	h.waitFor("the panel terminal is locked", func() bool {
		return item.observe && item.phase == shellLive && item.conn != nil && item.conn != first
	})
	tt.Frame()
	calls := h.attachCalls()
	if len(calls) == 0 || !calls[len(calls)-1].opts.Observe {
		t.Fatalf("the locked terminal attached with observe=%v", calls)
	}
	ux2HoverTip(t, tt, "lock terminal", "已锁定：只读观察；解开后可输入")

	first = item.conn
	if err := tt.Click("refresh terminal"); err != nil {
		t.Fatalf("refresh terminal: %v", err)
	}
	h.waitFor("the panel terminal reattached", func() bool {
		return item.phase == shellLive && item.conn != nil && item.conn != first
	})
	tt.Frame()

	if err := tt.Click("close terminal"); err != nil {
		t.Fatalf("close terminal: %v", err)
	}
	tt.Frame()
	if a.git.open {
		t.Fatal("the panel's close left the inspector open")
	}
	if a.terminals.selected != nil {
		t.Fatal("the panel's close left a terminal page")
	}
	if a.terminals.panel != nil {
		t.Fatal("the panel's close kept personal mode")
	}
	if item.conn != nil {
		t.Fatal("the panel's close kept the personal stream attached")
	}
	if a.terminalPageOpen() {
		t.Fatal("the panel's close opened a terminal page")
	}
	if _, ok := tt.Find("composer"); !ok {
		t.Fatalf("the chat column is not back: %q", tt.Texts())
	}
}

func TestInspectorTerminalHeadNewTerminalUsesProjectHost(t *testing.T) {
	h, _ := terminalsFocusFixture(t)
	a := h.app
	rec := testRemoteHostRecord(remoteHostTestID, "workspace")
	a.projects[0].HostID = remoteHostTestID
	a.remoteHosts = settingsHostManagerForTest(t, rec)
	a.remoteChats = map[string]*remoteChatLink{remoteHostTestID: {app: a, record: rec, state: remoteChatOnline}}
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		t.Fatal("the panel found no terminal target")
	}
	if on != "" || host.HostID != remoteHostTestID || host.Label != "workspace" {
		t.Fatalf("panel target = on %q host %+v, want the project's host", on, host)
	}
}

func TestInspectorTerminalHeadNewTerminalFallsBackToHost(t *testing.T) {
	h, _ := terminalsFocusFixture(t)
	a := h.app
	a.hc = nil
	a.shell.rpc = nil
	rec := testRemoteHostRecord(remoteHostTestID, "workspace")
	a.remoteHosts = settingsHostManagerForTest(t, rec)
	a.remoteChats = map[string]*remoteChatLink{remoteHostTestID: {app: a, record: rec, state: remoteChatOnline}}
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		t.Fatal("the panel found no terminal target")
	}
	if on != "" || host.HostID != remoteHostTestID || host.Label != "workspace" {
		t.Fatalf("panel target = on %q host %+v, want the paired host", on, host)
	}
}

func TestInspectorTerminalHeadNewTerminalUsesHCMachine(t *testing.T) {
	h, _ := terminalsFocusFixture(t)
	a := h.app
	a.projects[0].Machine = "builder"
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		t.Fatal("the panel found no terminal target")
	}
	if on != "builder" || host.HostID != "" {
		t.Fatalf("panel target = on %q host %+v, want the project's machine", on, host)
	}
}

func TestInspectorTerminalPanelPersonalRender(t *testing.T) {
	dir := renderEvidenceDir(t)
	h, tt := terminalsUIFixture(t)
	a := h.app
	a.inspector.tab = inspectorTerminal
	tt.Frame()
	if err := tt.Click("new terminal inspector"); err != nil {
		t.Fatalf("new terminal inspector: %v", err)
	}
	h.waitFor("the panel terminal is live", func() bool {
		return len(a.terminals.items) == 1 && a.terminals.items[0].phase == shellLive
	})
	tt.Frame()
	item := a.terminals.items[0]
	if !tt.HasText("fake terminal") {
		t.Fatalf("the panel does not draw the terminal surface: %q", tt.Texts())
	}
	if _, ok := tt.Find("composer"); !ok {
		t.Fatalf("the chat column is missing: %q", tt.Texts())
	}
	if !tt.HasText(item.name) {
		t.Fatalf("the panel head does not name the personal terminal: %q", tt.Texts())
	}
	captureRenderEvidence(t, dir, "terminal-panel-personal.png", tt)
}
