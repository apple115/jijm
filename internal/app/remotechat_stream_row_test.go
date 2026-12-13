package app

import (
	"testing"

	"jijm/internal/remote"
)

// A reply streams as a row with no document id, then lands as a document
// row. The stream row is written to the projection cache with everything
// else, so after a restart it is only visible to a complete snapshot. A
// snapshot that no longer names it must drop it: a fresh link has no memory
// of installing it, and without this the reply shows twice.
func TestRemoteChatCompleteSnapshotDropsCachedStreamRow(t *testing.T) {
	a := New("")
	const chatID = "chat-stream-1"
	c := &chatState{meta: Chat{ID: chatID, Title: "stream"}}
	c.items = []ChatItem{
		{ID: remoteRowPrefix + "1111111111111111", DocID: "1111111111111111", Kind: ChatUser, Text: "提交吧"},
		{ID: "as:as:pi:engine-2:5:0", Kind: ChatAssistant, Text: "已提交并推送", ReplyTo: "1111111111111111"},
		{ID: "notice:3", Kind: ChatNotice, Text: "local notice"},
		{ID: outboxItemPrefix + "abc", DocID: outboxItemPrefix + "abc", Kind: ChatUser, Text: "unsent"},
	}
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	link := &remoteChatLink{
		app:    a,
		chatID: chatID,
		state:  remoteChatOnline,
	}

	link.applyChatData(chatID, 2, []remote.ChatItem{
		{ID: "1111111111111111", Kind: "user", Text: "提交吧"},
		{ID: "2222222222222222", ReplyTo: "1111111111111111", Kind: "assistant", Text: "已提交并推送"},
	}, false)

	want := []string{remoteRowPrefix + "1111111111111111", remoteRowPrefix + "2222222222222222", "notice:3", outboxItemPrefix + "abc"}
	if len(c.items) != len(want) {
		t.Fatalf("len(c.items) = %d, want %d: %+v", len(c.items), len(want), c.items)
	}
	for i, id := range want {
		if c.items[i].ID != id {
			t.Fatalf("c.items[%d].ID = %q, want %q", i, c.items[i].ID, id)
		}
	}
}

// A truncated window cannot say what left it, so rows it does not name stay.
func TestRemoteChatTruncatedSnapshotKeepsCachedStreamRow(t *testing.T) {
	a := New("")
	const chatID = "chat-stream-2"
	c := &chatState{meta: Chat{ID: chatID, Title: "stream"}}
	c.items = []ChatItem{
		{ID: "as:as:pi:engine-2:5:0", Kind: ChatAssistant, Text: "older reply", ReplyTo: "1111111111111111"},
	}
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	link := &remoteChatLink{app: a, chatID: chatID, state: remoteChatOnline}

	link.applyChatData(chatID, 2, []remote.ChatItem{
		{ID: "2222222222222222", Kind: "user", Text: "later turn"},
	}, true)

	found := false
	for _, row := range c.items {
		found = found || row.ID == "as:as:pi:engine-2:5:0"
	}
	if len(c.items) != 2 || !found {
		t.Fatalf("truncated snapshot dropped a row it could not account for: %+v", c.items)
	}
}
