package app

import (
	"testing"
	"time"
)

func subtitleChat(items []ChatItem, updated time.Time) *chatState {
	c := newChatState("标题", "p1")
	c.items = items
	c.touchItems()
	c.meta.Updated = updated.UnixMilli()
	return c
}

func TestChatRowSubtitleRunningShowsToolThenNarration(t *testing.T) {
	now := time.Now()
	chat := subtitleChat([]ChatItem{
		{Kind: ChatUser, Text: "解析这个 tool 生成 agent"},
		{Kind: ChatAssistant, Text: "先拆调用结构"},
		{Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test ./internal/app", ToolDone: false},
	}, now)
	label, text := chatRowSubtitle(chat, chatRowWorking, Run{}, now)
	if label != "Running" || text != "go test ./internal/app" {
		t.Fatalf("running tool subtitle = %q / %q", label, text)
	}
	chat.items[2].ToolDone = true
	chat.touchItems()
	label, text = chatRowSubtitle(chat, chatRowWorking, Run{}, now)
	if label != "Running" || text != "先拆调用结构" {
		t.Fatalf("running narration subtitle = %q / %q", label, text)
	}
	// A reply from an earlier turn never stands in for the current one.
	chat.items = append(chat.items, ChatItem{Kind: ChatUser, Text: "新问题"})
	chat.touchItems()
	label, text = chatRowSubtitle(chat, chatRowWorking, Run{}, now)
	if label != "Running" || text != "" {
		t.Fatalf("running without current-turn text = %q / %q", label, text)
	}
}

func TestChatRowSubtitleRecentHourOnly(t *testing.T) {
	now := time.Now()
	items := []ChatItem{
		{Kind: ChatUser, Text: "规范内嵌图片"},
		{Kind: ChatAssistant, Text: "图片尺寸与间距正在统一。**其余保持不变**"},
	}
	recent := subtitleChat(items, now.Add(-10*time.Minute))
	label, text := chatRowSubtitle(recent, chatRowIdle, Run{}, now)
	if label != "" || text == "" {
		t.Fatalf("recent idle subtitle = %q / %q, want reply snippet only", label, text)
	}
	old := subtitleChat(items, now.Add(-2*time.Hour))
	label, text = chatRowSubtitle(old, chatRowIdle, Run{}, now)
	if label != "" || text != "" {
		t.Fatalf("old idle subtitle = %q / %q, want quiet row", label, text)
	}
}

func TestChatRowSubtitleWaitingStates(t *testing.T) {
	now := time.Now()
	chat := subtitleChat([]ChatItem{
		{Kind: ChatUser, Text: "跑一下测试"},
		{Kind: ChatPermission, PermissionState: permissionPending, ToolName: "Bash", ToolDetail: "go test ./..."},
	}, now)
	label, text := chatRowSubtitle(chat, chatRowApproval, Run{}, now)
	if label != "Waiting for approval" || text != "go test ./..." {
		t.Fatalf("approval subtitle = %q / %q", label, text)
	}
	chat.items[1] = ChatItem{Kind: ChatPermission, PermissionState: permissionPending,
		Questions: []ChatQuestion{{Header: "选择范围", Question: "跑全部还是只跑 app？"}}}
	chat.touchItems()
	label, text = chatRowSubtitle(chat, chatRowQuestion, Run{}, now)
	if label != "Needs your answer" || text != "选择范围" {
		t.Fatalf("question subtitle = %q / %q", label, text)
	}
}
