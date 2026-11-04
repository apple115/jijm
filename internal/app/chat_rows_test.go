package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/transcript"
)

func toolItem(id, cmd string, done, ok bool) ChatItem {
	return ChatItem{ID: id, Kind: ChatTool, ToolName: "Bash", ToolDetail: cmd, ToolDone: done, ToolOK: ok}
}

func TestChatRowsGroupsConsecutiveToolsOnly(t *testing.T) {
	items := []ChatItem{
		{ID: "user", Kind: ChatUser, Text: "hi"},
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", true, true),
		{ID: "asst", Kind: ChatAssistant, Text: "done"},
		toolItem("tool:3", "ls", true, true),
		toolItem("tool:4", "pwd", true, true),
		toolItem("tool:5", "whoami", true, true),
		{ID: "notice", Kind: ChatNotice, Text: "boom"},
	}

	rows := chatRows(items)
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want 5: %+v", len(rows), rows)
	}
	if rows[0].item.ID != "user" || rows[1].key() != "tool:1" || rows[2].item.ID != "asst" {
		t.Fatalf("unexpected rows %+v", rows)
	}
	if len(rows[1].tools) != 2 || rows[1].tools[0].ID != "tool:1" || rows[1].tools[1].ID != "tool:2" {
		t.Fatalf("first group %+v", rows[1])
	}
	if len(rows[3].tools) != 3 || rows[3].key() != "tool:3" {
		t.Fatalf("second group %+v", rows[3])
	}
	// A lone tool never folds: it stays the normal toolMessage row.
	for _, item := range []ChatItem{toolItem("tool:solo", "ls", true, true)} {
		lone := chatRows([]ChatItem{item})
		if len(lone) != 1 || len(lone[0].tools) != 0 || lone[0].item.ID != "tool:solo" {
			t.Fatalf("lone tool folded: %+v", lone)
		}
	}
}

func TestChatRowKeyMatchesRows(t *testing.T) {
	items := []ChatItem{
		{ID: "user", Kind: ChatUser},
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "pwd", true, true),
		toolItem("tool:3", "solo", true, true),
		{ID: "asst", Kind: ChatAssistant},
	}
	rows := chatRows(items)
	for i := range rows {
		if got, want := chatRowKey(items, i), rows[i].key(); got != want {
			t.Fatalf("key %d = %q, want %q", i, got, want)
		}
	}
}

func TestToolGroupExpandsAndCollapses(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", true, true),
	}
	tt := ui.NewTester(a.View, 1100, 720)

	if tt.HasText("git status") {
		t.Fatalf("a collapsed group should hide its first command: %q", tt.Texts())
	}
	if !tt.HasText("go test ./...") {
		t.Fatalf("the header should summarize the last command: %q", tt.Texts())
	}
	if err := tt.Click("tool group 2 go test ./..."); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("git status") || !tt.HasText("go test ./...") {
		t.Fatalf("expanded group misses a command: %q", tt.Texts())
	}
	if !a.toolGroups["tool:1"] {
		t.Fatalf("the group's open state was not stored: %+v", a.toolGroups)
	}

	if err := tt.Click("tool group 2 go test ./..."); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("git status") {
		t.Fatalf("collapsed group still shows its first command: %q", tt.Texts())
	}
	if a.toolGroups["tool:1"] {
		t.Fatalf("the group's closed state was not stored: %+v", a.toolGroups)
	}
}

func TestToolGroupHeaderShowsWorkWhileCollapsed(t *testing.T) {
	running, failed := toolGroupStatus([]ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "go test ./...", false, false),
	})
	if !running || failed {
		t.Fatalf("a group whose last call runs should be running, failed=%v", failed)
	}
	running, failed = toolGroupStatus([]ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "go test ./...", true, false),
	})
	if running || !failed {
		t.Fatalf("a group whose last call failed should be failed, running=%v", running)
	}

	a := New("")
	a.chat = []ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "go test ./...", false, false),
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if tt.HasText("git status") {
		t.Fatalf("running group should still start collapsed: %q", tt.Texts())
	}
}

func TestToolGroupOpenStateSurvivesChatSwitchAndReplay(t *testing.T) {
	session := []transcript.Item{
		{UUID: "u1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"git status"}`},
		{UUID: "u1", ToolResult: "clean", ToolOK: true},
		{UUID: "u1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"go test ./..."}`},
		{UUID: "u1", ToolResult: "ok", ToolOK: true},
	}
	items := historyItems(session)
	if key := chatRows(items)[0].key(); key != "hist:tool:u1:0" {
		t.Fatalf("history group key %q", key)
	}

	a := New("")
	first := newChatState("chat 1", "")
	first.items = items
	second := newChatState("chat 2", "")
	second.items = []ChatItem{{ID: "msg:2", Kind: ChatUser, Text: "other"}}
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	tt := ui.NewTester(a.View, 1100, 720)
	if err := tt.Click("tool group 2 go test ./..."); err != nil {
		t.Fatal(err)
	}
	if !a.toolGroups["hist:tool:u1:0"] {
		t.Fatalf("open state keyed by the first tool: %+v", a.toolGroups)
	}

	// Switch away and back: the same group stays open.
	a.loadActiveMirror(second)
	a.loadActiveMirror(first)
	tt.Frame()
	if !tt.HasText("git status") {
		t.Fatalf("group lost its open state on switch: %q", tt.Texts())
	}

	// A replay rebuilds the same keys from the transcript.
	a.chat = historyItems(session)
	tt.Frame()
	if !tt.HasText("git status") {
		t.Fatalf("group lost its open state on replay: %q", tt.Texts())
	}
}

func TestToolGroupRenderSmoke(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		{ID: "u", Kind: ChatUser, Text: "run the checks"},
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go build ./...", true, true),
		{ID: "a", Kind: ChatAssistant, Text: "done"},
		toolItem("tool:3", "go vet ./...", true, true),
		toolItem("tool:4", "go test ./...", false, false),
	}
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("run the checks") || !tt.HasText("done") {
		t.Fatalf("chat rows missing: %q", tt.Texts())
	}
}
