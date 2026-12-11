package app

import (
	"testing"
	"time"
)

// TestBotConversationViewHidesSubagentRows renders the real Bot page: the
// subagent's note and tool line must not be on screen, while the Bot's reply
// and Task capsule are.
func TestBotConversationViewHidesSubagentRows(t *testing.T) {
	a, tt, bot, _, _, _ := botSurfaceFixture(t)
	now := time.Now()
	bot.items = []ChatItem{
		{ID: "bot-reply", Kind: ChatAssistant, Text: "测试已核对。", Time: now},
		{ID: "bot-task", Kind: ChatTool, ToolName: "Task", ToolDetail: "check tests", Time: now},
		{ID: "sub-note", Kind: ChatAssistant, Text: "Let me check tests.", Time: now, Subagent: true},
		{ID: "sub-read", Kind: ChatTool, ToolName: "Read", ToolDetail: "/tmp/a.go", Time: now, Subagent: true},
	}
	bot.touchItems()
	a.loadActiveMirror(bot)
	tt.Frame()
	if err := tt.Click("turn process 执行过程 1 步"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)

	if tt.HasText("Let me check tests.") {
		t.Fatalf("subagent narration is on the Bot page: %q", tt.Texts())
	}
	if tt.HasText("a.go") {
		t.Fatalf("subagent Read row is on the Bot page: %q", tt.Texts())
	}
	if !tt.HasText("测试已核对。") {
		t.Fatalf("the Bot's own reply is missing: %q", tt.Texts())
	}
	if !tt.HasText("Task") {
		t.Fatalf("the Bot's own Task capsule is missing: %q", tt.Texts())
	}
}
