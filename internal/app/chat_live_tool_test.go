package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestChatLiveToolID(t *testing.T) {
	tool := func(id string, done bool) ChatItem {
		return ChatItem{ID: id, Kind: ChatTool, ToolName: "Bash", ToolDetail: id, ToolDone: done}
	}
	cases := []struct {
		name    string
		items   []ChatItem
		working bool
		want    string
	}{
		{"newest call", []ChatItem{tool("tool:1", false)}, true, "tool:1"},
		{"newest call of a run", []ChatItem{tool("tool:1", true), tool("tool:2", false)}, true, "tool:2"},
		{"notice keeps the edge", []ChatItem{tool("tool:1", false), {ID: "n1", Kind: ChatNotice}}, true, "tool:1"},
		{"resolved approval keeps the edge", []ChatItem{tool("tool:1", false), {ID: "p1", Kind: ChatPermission, PermissionState: "allowed"}}, true, "tool:1"},
		{"pending approval ends the edge", []ChatItem{tool("tool:1", false), {ID: "p1", Kind: ChatPermission, PermissionState: permissionPending}}, true, ""},
		{"newer reply ends the edge", []ChatItem{tool("tool:1", false), {ID: "a1", Kind: ChatAssistant, Text: "ok"}}, true, ""},
		{"newer message ends the edge", []ChatItem{tool("tool:1", false), {ID: "u1", Kind: ChatUser, Text: "next"}}, true, ""},
		{"subagent rows stay hidden", []ChatItem{tool("tool:1", false), {ID: "tool:2", Kind: ChatTool, Subagent: true}}, true, "tool:1"},
		{"idle chat", []ChatItem{tool("tool:1", false)}, false, ""},
		{"no rows", nil, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatLiveToolID(tc.items, tc.working); got != tc.want {
				t.Fatalf("live tool = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChatToolStateLabelNeedsLiveness(t *testing.T) {
	open := ChatItem{ID: "tool:1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "grpcurl"}
	if got := chatToolStateLabel(open, true); got != "运行中" {
		t.Fatalf("live label = %q", got)
	}
	if got := chatToolStateLabel(open, false); got != "状态未知" {
		t.Fatalf("ended label = %q", got)
	}
	if got := chatToolStateLabel(ChatItem{Kind: ChatTool, ToolUnknown: true}, false); got != "状态未知" {
		t.Fatalf("replayed label = %q", got)
	}
	if got := chatToolStateLabel(ChatItem{Kind: ChatTool, ToolDone: true, ToolOK: true}, true); got != "" {
		t.Fatalf("success label = %q", got)
	}
	if got := chatToolStateLabel(ChatItem{Kind: ChatTool, ToolDone: true}, true); got != "失败" {
		t.Fatalf("failure label = %q", got)
	}
}

func TestToolRowsStopRunningWhenTheChatIsIdle(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		toolItem("tool:1", "git status", false, false),
		toolItem("tool:2", "grpcurl", false, false),
	}
	a.processCard = processCardState{open: true, chatID: a.activeChatID, key: "tool:1"}
	a.toolGroups["tool:1"] = true
	a.toolGroups["tool:2"] = true
	a.orchWorking = true
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if n := countText(tt.Texts(), "运行中"); n != 1 {
		t.Fatalf("running labels = %d, want only the newest call: %q", n, tt.Texts())
	}
	if n := countText(tt.Texts(), "状态未知"); n != 1 {
		t.Fatalf("unknown labels = %d, want the older call: %q", n, tt.Texts())
	}
	a.orchWorking = false
	tt.Frame()
	tt.Frame()
	if n := countText(tt.Texts(), "运行中"); n != 0 {
		t.Fatalf("an idle chat still says 运行中: %q", tt.Texts())
	}
	if n := countText(tt.Texts(), "状态未知"); n != 2 {
		t.Fatalf("unknown labels = %d, want both calls: %q", n, tt.Texts())
	}
}

func TestProcessChipSettlesWhenTheTurnEnds(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		{ID: "msg:1", Kind: ChatUser, Text: "go"},
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", false, false),
	}
	a.orchWorking = true
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("执行中 · 2 步") {
		t.Fatalf("running chip missing: %q", tt.Texts())
	}
	if tt.HasText("已执行 2 个步骤") {
		t.Fatalf("running chip already reads as settled: %q", tt.Texts())
	}

	a.chat[2].ToolDone, a.chat[2].ToolOK = true, true
	a.chat[2].ToolEnd = time.Now()
	a.orchWorking = false
	tt.Frame()
	if tt.HasText("执行中 · 2 步") || !tt.HasText("已执行 2 个步骤") {
		t.Fatalf("chip did not settle after the turn: %q", tt.Texts())
	}
}

func TestProcessChipNamesTheRunningStep(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		{ID: "msg:1", Kind: ChatUser, Text: "go"},
		toolItem("tool:1", "git status", true, true),
		{ID: "tool:2", Kind: ChatTool, ToolName: "Edit", ToolInput: []byte(`{"file_path":"internal/app/chat_process_view.go"}`)},
	}
	a.orchWorking = true
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("执行中 · 2 步") {
		t.Fatalf("running chip missing: %q", tt.Texts())
	}
	if !tt.HasText("Edit · chat_process_view.go") {
		t.Fatalf("running step line missing: %q", tt.Texts())
	}

	a.chat[2].ToolDone, a.chat[2].ToolOK = true, true
	a.chat[2].ToolEnd = time.Now()
	a.orchWorking = false
	tt.Frame()
	if !tt.HasText("已执行 2 个步骤") {
		t.Fatalf("chip did not settle after the turn: %q", tt.Texts())
	}
	if tt.HasText("Edit · chat_process_view.go") {
		t.Fatalf("settled turn still shows the running step: %q", tt.Texts())
	}
}

func countText(texts []string, want string) int {
	n := 0
	for _, text := range texts {
		if text == want {
			n++
		}
	}
	return n
}
