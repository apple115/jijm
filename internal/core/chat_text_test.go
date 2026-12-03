package core

import "testing"

func TestLastAssistantTextUsesTheLatestReplyOfTheCurrentTurn(t *testing.T) {
	items := []ChatItem{
		{Kind: ChatUser, Text: "first"},
		{Kind: ChatAssistant, Text: "old reply"},
		{Kind: ChatUser, Text: "second"},
		{Kind: ChatAssistant, Text: "subagent note", Subagent: true},
		{Kind: ChatAssistant, Text: "  new reply  "},
	}
	if got := LastAssistantText(items); got != "new reply" {
		t.Fatalf("LastAssistantText = %q, want new reply", got)
	}
}

func TestLastAssistantTextIgnoresAnEmptyTurn(t *testing.T) {
	items := []ChatItem{
		{Kind: ChatUser, Text: "question"},
		{Kind: ChatAssistant, Text: "   "},
		{Kind: ChatAssistant, Text: "done"},
		{Kind: ChatUser, Text: "next"},
	}
	if got := LastAssistantText(items); got != "" {
		t.Fatalf("LastAssistantText = %q, want empty after the last user message", got)
	}
}
