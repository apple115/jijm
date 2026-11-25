package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestChatContextHistoryAndInspector(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	const chatID = "12345678"
	chat := &chatState{meta: Chat{ID: chatID}}
	a := &App{chats: []*chatState{chat}, activeChatID: chatID}
	first := json.RawMessage(`{"response":{"subtype":"success","request_id":"jijm-context-first","response":{"totalTokens":10000,"maxTokens":100000}}}`)
	second := json.RawMessage(`{"response":{"subtype":"success","request_id":"jijm-context-next","response":{"totalTokens":25000,"maxTokens":100000,"apiUsage":{"input_tokens":5000,"cache_read_input_tokens":20000},"categories":[{"id":"messages","tokens":25000,"kind":"used"},{"id":"free_space","tokens":75000,"kind":"free"}],"messageBreakdown":{"toolResultTokens":15000}}}}`)
	a.recordChatContext(chat, first)
	a.recordChatContext(chat, first)
	a.recordChatContext(chat, second)
	chat.contextUsage = chatContextState{}
	chat.contextUsage.load(chatID)
	if snapshots := chat.contextUsage.snapshots; len(snapshots) != 2 || snapshots[1].Round != 2 {
		t.Fatalf("persisted history = %+v", snapshots)
	}
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(252).FillHeight().Children(func() { a.chatContextView(c) })
	}, 252, 440)
	tester.Frame()
	free, ok := tester.Find("上下文 剩余空间")
	if !ok || free.W < 150 {
		t.Fatalf("free space tile = %+v, want about 75%% of the panel", free)
	}
	tool, ok := tester.Find("上下文 工具结果")
	if !ok || tool.W <= 0 || tool.H <= 0 {
		t.Fatalf("tool result tile = %+v", tool)
	}
	if _, ok := tester.Find("缓存 80%"); !ok {
		t.Fatalf("cache hit not rendered: %v", tester.Texts())
	}
	if err := tester.Click("图例 工具结果"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, ok := tester.Find("工具结果 · 15000 tokens（Claude Code 估算）"); !ok {
		t.Fatalf("tool detail not rendered: %v", tester.Texts())
	}
	if err := tester.Click("查看请求轮次"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("第 1 轮"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, ok := tester.Find("10K"); !ok {
		t.Fatalf("first snapshot not rendered: %v", tester.Texts())
	}
}
