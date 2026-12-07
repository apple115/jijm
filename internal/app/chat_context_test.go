package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func TestChatContextHistoryRecording(t *testing.T) {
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
}

func TestChatHeaderHasNoContextButton(t *testing.T) {
	a, _, _ := composerFixture(t)
	tt := ui.NewTester(a.chatHeader, float32(900), float32(int(jui.ChatHeaderHeight)))
	tt.Frame()
	if _, ok := tt.AccessNamed("chat context"); ok {
		t.Fatalf("chat header still has the context button: %q", tt.Texts())
	}
	if tt.HasText("上下文") {
		t.Fatalf("chat header still shows 上下文: %q", tt.Texts())
	}
}
