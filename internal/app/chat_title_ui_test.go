package app

import (
	"strings"
	"testing"
)

func TestChatTitleNotificationsNameNewSession(t *testing.T) {
	t.Run("turn end", func(t *testing.T) {
		a, fake, posted := notificationHarness(t)
		c := a.active()
		c.meta.Title, c.meta.ProjectID = "chat 9", "p1"
		finishNotificationTurn(a, c, "one", false)
		notificationPost(t, posted)
		_, shown := fake.snapshot()
		if len(shown) != 1 || shown[0].Body != "已修复登录，请检查重新登录。" {
			t.Fatalf("turn-end notification = %+v, want the delivered result", shown)
		}
	})

	t.Run("chat prompt", func(t *testing.T) {
		a, fake, posted := notificationHarness(t)
		c := a.active()
		c.meta.Title, c.meta.ProjectID = "chat 9", "p1"
		a.activeChatID = "bbbbbbbb" // another chat is open, so the toast names this one
		a.notifyChatPrompt(c, "需要批准")
		notificationPost(t, posted)
		_, shown := fake.snapshot()
		if len(shown) != 1 || shown[0].Body != "新会话：需要批准" {
			t.Fatalf("prompt notification = %+v, want body 新会话：需要批准", shown)
		}
		if len(a.notices) != 1 || a.notices[0].text != "新会话：需要批准" {
			t.Fatalf("prompt toast = %+v, want it to name 新会话", a.notices)
		}
	})
}

func TestChatTitleBackgroundOrchestratorExitNotice(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	second.orch = &fakeOrch{}
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	a.onChatOrchestratorClosed(second)

	if len(a.notices) != 1 || !a.notices[0].isErr {
		t.Fatalf("no background-chat error toast: %+v", a.notices)
	}
	text := a.notices[0].text
	if !strings.Contains(text, "新会话") || strings.Contains(text, "chat 2") {
		t.Fatalf("orchestrator-exit toast = %q, want 新会话 and no raw placeholder", text)
	}
}

func TestChatTitleDeleteConfirmationName(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "chat 1", "chat 2")
	a.requestDeleteChat(chats[1].meta.ID)
	if !a.confirmDialog.open || a.confirmDialog.name != "新会话" {
		t.Fatalf("delete confirmation = %+v, want the mapped 新会话", a.confirmDialog)
	}
}
