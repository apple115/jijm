package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

func named(s string) *string { return &s }

func u8(v uint8) *uint8 { return &v }

func workingTerminal(address, title, kind, runID string) hc.Terminal {
	return hc.Terminal{
		Address:  address,
		Name:     named(title),
		State:    "live",
		Title:    title,
		Turn:     2,
		Cwd:      "/srv/app",
		Reported: true,
		Status:   &hc.Status{State: "working"},
		Labels:   map[string]string{"jijm.run": runID, "jijm.kind": kind},
	}
}

func TestEmptyShell(t *testing.T) {
	a := New("")
	tt := ui.NewTester(a.View, 1100, 720)
	for _, want := range []string{"new session sidebar", "toggle inspector", "运行", "empty chat", "new worker", "send", "hc status"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"jijm", "没有 run", "对话区为空", "只读观察", "RUNS", "MACHINES"} {
		if tt.HasText(unwanted) {
			t.Errorf("text %q should not be in the icon UI: %q", unwanted, tt.Texts())
		}
	}
}

func TestSnapshotRendersRunRows(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
		func() hc.Terminal {
			term := workingTerminal("box/t8", "review", "codex", "fedcba9876543210")
			term.Status = &hc.Status{State: "blocked", Kind: "permission"}
			return term
		}(),
	}})
	tt := ui.NewTester(a.View, 1100, 720)

	for _, want := range []string{
		"fix-auth", "review",
		"t7", "box/t8",
	} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	if tt.HasText("机器") {
		t.Errorf("the retired machines section is still drawn: %q", tt.Texts())
	}
	if len(a.runs) != 2 {
		t.Fatalf("runs %+v", a.runs)
	}
	var box Run
	for _, r := range a.runs {
		if r.Terminal == "box/t8" {
			box = r
		}
	}
	if box.Host != "box" || box.Status != "blocked" || box.StatusKind != "permission" {
		t.Fatalf("run %+v", box)
	}
	if len(a.machines) != 2 || a.machines[0].Name != "local" || a.machines[1].Name != "box" {
		t.Fatalf("machines %+v", a.machines)
	}
	if a.selectedRun != a.runs[0].ID {
		t.Fatalf("initial selection %q", a.selectedRun)
	}
}

func TestRunCardOpens(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	tt := ui.NewTester(a.View, 1100, 720)
	if tt.HasText("refresh worker screen") {
		t.Fatalf("card should start collapsed: %q", tt.Texts())
	}
	if err := tt.Click("run card fix-auth"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("refresh worker screen") {
		t.Errorf("card actions did not open: %q", tt.Texts())
	}
}

func TestChatKeepsMessagesAndOneCardPerRun(t *testing.T) {
	a := New("")
	first := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	second := workingTerminal("t8", "review", "codex", "fedcba9876543210")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{first, second}})
	a.appendUser("hello")

	if len(a.chat) != 3 {
		t.Fatalf("chat %+v", a.chat)
	}
	if a.chat[2].Kind != ChatUser || a.chat[2].Text != "hello" {
		t.Fatalf("message %+v", a.chat[2])
	}

	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{first}})
	if len(a.chat) != 2 {
		t.Fatalf("chat after removal %+v", a.chat)
	}
	if a.chat[0].RunID != "0123456789abcdef" || a.chat[1].Kind != ChatUser {
		t.Fatalf("chat %+v", a.chat)
	}

	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("hello") {
		t.Fatalf("message not shown: %q", tt.Texts())
	}
}

func TestPendingSelectionWaitsForCreatedRun(t *testing.T) {
	a := New("")
	other := workingTerminal("t7", "other", "claude", "0123456789abcdef")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{other}})

	a.pendingSelect = "fedcba9876543210"
	a.syncSelection()
	if a.selectedRun == "fedcba9876543210" {
		t.Fatal("selected a run that does not exist")
	}
	if a.selectedRun != "0123456789abcdef" {
		t.Fatalf("selection moved to %q", a.selectedRun)
	}

	created := workingTerminal("t8", "new", "claude", "fedcba9876543210")
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{other, created}})
	if a.selectedRun != "fedcba9876543210" {
		t.Fatalf("pending selection ignored: %q", a.selectedRun)
	}
}

func TestStatusEventUpdatesCardAndDetail(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	if a.runs[0].Status != "working" {
		t.Fatalf("initial run %+v", a.runs[0])
	}

	a.applyEvent(hc.Event{
		Seq:      2,
		Type:     "status",
		Terminal: "t7",
		Data:     json.RawMessage(`{"status":{"state":"blocked","kind":"permission","msg":"Allow Bash?"},"reported":true}`),
	})
	if a.runs[0].Status != "blocked" || a.runs[0].StatusKind != "permission" ||
		a.runs[0].StatusMsg != "Allow Bash?" {
		t.Fatalf("run %+v", a.runs[0])
	}
	if a.runs[0].Turn != 2 {
		t.Fatalf("turn %+v", a.runs[0])
	}
}

func TestClickingRunSelectsIt(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
		workingTerminal("t8", "review", "codex", "fedcba9876543210"),
	}})
	// The Runs section opens on its header; this test clicks a run row.
	a.sidebarView().runsOpen = true
	tt := ui.NewTester(a.View, 1100, 720)
	if a.selectedRun != "0123456789abcdef" {
		t.Fatalf("initial selection %q", a.selectedRun)
	}
	if err := tt.Click("run row review"); err != nil {
		t.Fatal(err)
	}
	if a.selectedRun != "fedcba9876543210" {
		t.Fatalf("selection %q", a.selectedRun)
	}
}

func TestSelectionFollowsRunIDWhenRowsMove(t *testing.T) {
	a := New("")
	first := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	first.CreatedMS = 2000
	second := workingTerminal("t8", "review", "codex", "fedcba9876543210")
	second.CreatedMS = 1000
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{first, second}})

	if a.runs[0].ID != "fedcba9876543210" {
		t.Fatalf("order %+v", a.runs)
	}
	a.selectedRun = "0123456789abcdef"
	a.selectedIdx = 0
	a.refresh()
	if a.runs[a.selectedIdx].ID != "0123456789abcdef" {
		t.Fatalf("selection moved: %+v at %d", a.runs, a.selectedIdx)
	}
}

func TestMissingHCStatusIsOnTheIcon(t *testing.T) {
	a := New("")
	a.conn = hc.ConnStatus{Err: hc.ErrHCPath}
	tt := ui.NewTester(a.View, 1100, 720)
	if !tt.HasText("hc status") {
		t.Fatalf("the connection icon is missing: %q", tt.Texts())
	}
	_, hint := a.connHint()
	if !strings.Contains(hint, "未安装 hc") {
		t.Fatalf("hint %q", hint)
	}
}

func TestRunsFromIgnoresUnlabeledAndPrefersLive(t *testing.T) {
	unlabeled := workingTerminal("t1", "shell", "", "")
	delete(unlabeled.Labels, "jijm.run")

	finished := workingTerminal("t2", "old", "claude", "aaaa")
	finished.State = "finished"
	live := workingTerminal("t3", "new", "claude", "aaaa")

	runs := runsFrom(hc.StateFrom(1, []hc.Terminal{unlabeled, finished, live}))
	if len(runs) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	if runs[0].Terminal != "t3" || runs[0].Status != "working" {
		t.Fatalf("run %+v", runs[0])
	}
}

func TestRunCarriesBlockedDetail(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	term.Status = &hc.Status{
		State:    "blocked",
		Kind:     "permission",
		Msg:      "Allow Bash?",
		App:      "claude",
		Title:    "fix auth",
		Progress: u8(42),
	}
	runs := runsFrom(hc.StateFrom(1, []hc.Terminal{term}))
	if len(runs) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	r := runs[0]
	if r.StatusKind != "permission" || r.StatusMsg != "Allow Bash?" ||
		r.StatusApp != "claude" || r.StatusTitle != "fix auth" {
		t.Fatalf("run %+v", r)
	}
	if r.Progress == nil || *r.Progress != 42 {
		t.Fatalf("progress %+v", r.Progress)
	}
}

func TestTerminalStatusNeverGuesses(t *testing.T) {
	tests := []struct {
		term hc.Terminal
		want string
	}{
		{hc.Terminal{State: "live", Reported: false}, "unknown"},
		{hc.Terminal{State: "live", Reported: true}, "unknown"},
		{hc.Terminal{State: "live", Reported: true, Status: &hc.Status{State: "working"}}, "working"},
		{hc.Terminal{State: "finished", Reported: true, Status: &hc.Status{State: "working"}}, "finished"},
		{hc.Terminal{State: "lost"}, "lost"},
	}
	for _, tc := range tests {
		if got := terminalStatus(tc.term); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.term, got, tc.want)
		}
	}
}

func TestRefreshMachinesMergesListAndRunHosts(t *testing.T) {
	a := New("")
	a.conn = hc.ConnStatus{RPC: hc.Connected, Events: hc.Connected}
	a.machineInfo = []hc.MachineView{{
		Name:    "box",
		Host:    "box.local",
		Version: "0.1.17",
		State:   "connected",
	}}
	a.runs = []Run{{Host: "gpu"}, {Host: "box"}}
	a.refreshMachines()

	if len(a.machines) != 3 {
		t.Fatalf("machines %+v", a.machines)
	}
	if a.machines[0].Name != "local" || a.machines[0].State != "connected" {
		t.Fatalf("local %+v", a.machines[0])
	}
	if a.machines[1].Name != "box" || a.machines[1].Host != "box.local" {
		t.Fatalf("box %+v", a.machines[1])
	}
	if a.machines[2].Name != "gpu" || a.machines[2].State != "unknown" {
		t.Fatalf("gpu %+v", a.machines[2])
	}
}

func TestStripANSI(t *testing.T) {
	in := "\x1b[31mred\x1b[0m plain\r\n\x1b]0;title\x07text"
	if got := stripANSI(in); got != "red plain\ntext" {
		t.Fatalf("got %q", got)
	}
}

func TestNewRunID(t *testing.T) {
	id := newRunID()
	if len(id) != 16 {
		t.Fatalf("id %q", id)
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			t.Fatalf("id %q", id)
		}
	}
}

func TestRunErrorNamesMissingTemplate(t *testing.T) {
	err := &hc.RPCError{Code: -32000, Message: "not_found"}
	if got := runError("claude", err); !strings.Contains(got, "jijm-claude") {
		t.Fatalf("error text %q", got)
	}
}

func TestInspectorOpensWithoutHC(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "abcdef01", Name: "app", Path: "/tmp/app"}}
	a.selectedProjectID = "abcdef01"

	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("toggle inspector"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.git.open {
		t.Fatal("the inspector did not open without hc")
	}
	if !tt.HasText("hc 未连接") {
		t.Fatalf("Git did not say why it is empty: %q", tt.Texts())
	}

	// The Browser tab lives in the same column and needs no connection.
	if err := tt.Click("browser tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.inspector.tab != inspectorBrowser {
		t.Fatalf("tab = %d, want browser", a.inspector.tab)
	}
	if _, ok := tt.Find("no browser page"); !ok {
		t.Fatalf("the browser tab did not render: %q", tt.Texts())
	}
}

func TestNotificationsSeedAndDedupe(t *testing.T) {
	a := New("")
	blocked := workingTerminal("t7", "fix", "claude", "0123456789abcdef")
	blocked.Status = &hc.Status{State: "blocked", Kind: "permission"}

	// The first snapshot only seeds: an already-blocked worker is not
	// news at startup (docs/architecture.md 9.3).
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{blocked}})
	if !a.notifySeeded || !a.notified["t7|2|blocked"] {
		t.Fatalf("seed %+v", a.notified)
	}

	done := workingTerminal("t8", "docs", "pi", "fedcba9876543210")
	done.Status = &hc.Status{State: "done"}
	done.Turn = 1
	a.applySnapshot(hc.Snapshot{Seq: 2, Terminals: []hc.Terminal{blocked, done}})
	if !a.notified["t8|1|done"] {
		t.Fatalf("new terminal state not marked: %+v", a.notified)
	}

	for _, status := range []string{"working", "idle", "unknown"} {
		if key := notifyKey(Run{Terminal: "t1", Turn: 1, Status: status}); key != "" {
			t.Errorf("%s notified with key %q", status, key)
		}
	}
}
