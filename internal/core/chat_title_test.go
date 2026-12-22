package core

import "testing"

func TestCleanAutoChatTitle(t *testing.T) {
	cases := map[string]string{
		"  「侧边栏标题与更新提示」  ":      "侧边栏标题与更新提示",
		"`LayerFS 替换 worktree`": "LayerFS 替换 worktree",
		"chat 3":                "",
		"  \n ":                 "",
		"\"\"":                  "",
	}
	for raw, want := range cases {
		if got := CleanAutoChatTitle(raw); got != want {
			t.Errorf("CleanAutoChatTitle(%q) = %q, want %q", raw, got, want)
		}
	}
	long := "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十"
	if got := []rune(CleanAutoChatTitle(long)); len(got) > ChatTitleRunes {
		t.Fatalf("long title kept %d runes, limit %d", len(got), ChatTitleRunes)
	}
}

func TestBuildChatTitleInputKeepsFirstAndRecentText(t *testing.T) {
	items := []ChatItem{
		{Kind: ChatUser, Text: "第一句提问"},
		{Kind: ChatTool, Text: "ignored"},
		{Kind: ChatAssistant, Text: "第一轮回答"},
		{Kind: ChatNotice, Text: "notice"},
		{Kind: ChatAssistant, Text: "子代理", Subagent: true},
		{Kind: ChatUser, Text: "  第二句\n提问  "},
	}
	in, ok := BuildChatTitleInput("chat 1", items)
	if !ok {
		t.Fatal("expected usable input")
	}
	if in.FirstUser != "第一句提问" || in.Current != "chat 1" {
		t.Fatalf("input = %+v", in)
	}
	if len(in.Recent) != 3 {
		t.Fatalf("recent = %+v, want user/assistant/user only", in.Recent)
	}
	if in.Recent[2].Role != "user" || in.Recent[2].Text != "第二句 提问" {
		t.Fatalf("last recent = %+v", in.Recent[2])
	}
	if _, ok := BuildChatTitleInput("x", []ChatItem{{Kind: ChatAssistant, Text: "only reply"}}); ok {
		t.Fatal("input without a user message should be rejected")
	}
}
