package app

import (
	"testing"
)

func TestChatTitleDeleteConfirmationName(t *testing.T) {
	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "chat 1", "chat 2")
	// A sent message keeps the confirmation (and would normally have
	// replaced the default title); an untouched chat deletes at once.
	chats[1].items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "hello"}}
	a.requestDeleteChat(chats[1].meta.ID)
	if !a.confirmDialog.open || a.confirmDialog.name != "新会话" {
		t.Fatalf("delete confirmation = %+v, want the mapped 新会话", a.confirmDialog)
	}
}
