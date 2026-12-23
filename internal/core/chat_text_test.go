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

func TestChatBoardSummaryReportsExecRunning(t *testing.T) {
	items := []ChatItem{
		{Kind: ChatUser, Text: "first", ExecState: "running"},
		{Kind: ChatAssistant, Text: "reply"},
	}
	if _, _, _, running := ChatBoardSummary(items); !running {
		t.Fatal("a user item marked running must report execRunning")
	}
	settled := []ChatItem{
		{Kind: ChatUser, Text: "first", ExecState: "done"},
		{Kind: ChatAssistant, Text: "reply"},
	}
	if _, _, _, running := ChatBoardSummary(settled); running {
		t.Fatal("a settled exec must not report execRunning")
	}
	otherKind := []ChatItem{{Kind: ChatAssistant, Text: "note", ExecState: "running"}}
	if _, _, _, running := ChatBoardSummary(otherKind); running {
		t.Fatal("exec-running on a non-user item is not a running chat")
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
