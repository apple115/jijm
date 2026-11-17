package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestBotConversationHidesSubagentProcess drives one Bot turn through the SDK
// projection: the subagent's narration and tool call must stay out of the
// rendered conversation, while the Bot's own reply and its Task capsule stay.
// The raw rows remain in the chat data so a replay or the model context is
// never rewritten.
func TestBotConversationHidesSubagentProcess(t *testing.T) {
	a := New("")
	c := a.active()
	if c == nil {
		t.Fatal("no active chat")
	}
	c.meta.Role = ChatRoleBot
	c.meta.BotID = "p1"

	// A subagent's own turn: parent_tool_use_id names the Task call that
	// started it.
	a.applySDKFor(c, json.RawMessage(`{
		"type":"assistant","uuid":"sub-1","parent_tool_use_id":"task-tool",
		"message":{"role":"assistant","content":[
			{"type":"text","text":"Let me check tests for the project-before-chats order."},
			{"type":"tool_use","id":"sub-read","name":"Read","input":{"file_path":"/tmp/a.go"}}
		]}
	}`))
	// The Bot's own message and the Task call it made.
	a.applySDKFor(c, json.RawMessage(`{
		"type":"assistant","uuid":"main-1","parent_tool_use_id":null,
		"message":{"role":"assistant","content":[
			{"type":"text","text":"我先让子代理核对测试。"},
			{"type":"tool_use","id":"task-tool","name":"Task","input":{"description":"check tests"}}
		]}
	}`))
	a.applySDKFor(c, json.RawMessage(`{
		"type":"user","parent_tool_use_id":"task-tool",
		"message":{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"sub-read","content":"sub output"}
		]}
	}`))
	a.applySDKFor(c, json.RawMessage(`{
		"type":"user","parent_tool_use_id":null,
		"message":{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"task-tool","content":"done"}
		]}
	}`))

	// Filtering is a view rule: the row survives in the chat data so the
	// document, the model context and a future replay keep their record.
	var kept bool
	for _, item := range c.items {
		if strings.Contains(item.Text, "Let me check tests") {
			kept = true
		}
	}
	if !kept {
		t.Fatal("the subagent row was dropped from the chat data")
	}

	rows := chatRows(c.items)
	var rendered strings.Builder
	var tools []string
	for _, row := range rows {
		if len(row.tools) > 0 {
			for _, tool := range row.tools {
				tools = append(tools, tool.ToolName)
			}
			continue
		}
		if row.item.Kind == ChatTool {
			tools = append(tools, row.item.ToolName)
		}
		if row.item.Kind == ChatAssistant {
			rendered.WriteString(row.item.Text)
			rendered.WriteString("\n")
		}
	}
	if strings.Contains(rendered.String(), "Let me check tests") {
		t.Fatalf("subagent narration rendered in the Bot conversation: %q", rendered.String())
	}
	if !strings.Contains(rendered.String(), "我先让子代理核对测试。") {
		t.Fatalf("the Bot's own reply is missing: %q", rendered.String())
	}
	if !slices.Contains(tools, "Task") {
		t.Fatalf("the Bot's own Task tool row is missing: %v", tools)
	}
	if slices.Contains(tools, "Read") {
		t.Fatalf("the subagent's Read tool row rendered: %v", tools)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want the Bot reply and the Task capsule: %+v", len(rows), rows)
	}
}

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

// TestSubagentTagSurvivesChatDocumentReplay proves the view rule does not
// rewrite the chat document: a subagent row is still there after a close and
// reopen, carrying the tag that keeps it out of the conversation.
func TestSubagentTagSurvivesChatDocumentReplay(t *testing.T) {
	a, svc, c, dir := newChatDocsHarness(t)
	c.meta.Role = ChatRoleBot

	a.applySDKFor(c, json.RawMessage(`{
		"type":"assistant","uuid":"sub-1","parent_tool_use_id":"task-tool",
		"message":{"role":"assistant","content":[
			{"type":"text","text":"Let me collect the remaining exact line numbers."}
		]}
	}`))
	a.applySDKFor(c, json.RawMessage(`{
		"type":"assistant","uuid":"main-1","parent_tool_use_id":null,
		"message":{"role":"assistant","content":[{"type":"text","text":"核对完了。"}]}
	}`))

	live := c.items
	if len(live) != 2 || !live[0].Subagent || live[1].Subagent {
		t.Fatalf("live rows = %+v, want one tagged subagent row and one Bot row", live)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	loaded := loadChatDocItems(t, reopened, c.meta.ID)
	if len(loaded) != 2 {
		t.Fatalf("loaded rows = %d, want 2: %+v", len(loaded), loaded)
	}
	subagentRows := 0
	for _, item := range loaded {
		if item.Subagent {
			subagentRows++
			if item.Text != "Let me collect the remaining exact line numbers." {
				t.Fatalf("tagged row text = %q", item.Text)
			}
		}
	}
	if subagentRows != 1 {
		t.Fatalf("loaded subagent rows = %d, want 1: %+v", subagentRows, loaded)
	}
}

// TestBotEventReplySkipsSubagentText keeps a run's reported reply to the
// Bot's own words: a subagent's narration must not become the run summary.
func TestBotEventReplySkipsSubagentText(t *testing.T) {
	a := New("")
	c := a.active()
	c.meta.Role = ChatRoleBot
	turn := newBotEventTurn("check the tests")
	turn.sent = true
	c.botEvent = turn

	a.captureBotEventReply(c, json.RawMessage(`{
		"type":"assistant","uuid":"sub-1","parent_tool_use_id":"task-tool",
		"message":{"role":"assistant","content":[{"type":"text","text":"Let me check tests."}]}
	}`))
	a.captureBotEventReply(c, json.RawMessage(`{
		"type":"assistant","uuid":"main-1","parent_tool_use_id":null,
		"message":{"role":"assistant","content":[{"type":"text","text":"测试已核对。"}]}
	}`))

	if got := turn.reply.String(); got != "测试已核对。" {
		t.Fatalf("bot run reply = %q, want only the Bot's own text", got)
	}
}
