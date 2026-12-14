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

// An ephemeral stream row (as:…, no document id) lives only in the host's live
// turn tail and never in persisted history. Even a truncated snapshot that
// stops naming it means it has retired, while older persisted document rows,
// still-streaming rows, notices and outbox rows stay.
func TestRemoteChatTruncatedSnapshotDropsCachedStreamRowAndKeepsOlderDocRows(t *testing.T) {
	a := New("")
	const chatID = "chat-stream-2"
	c := &chatState{meta: Chat{ID: chatID, Title: "stream"}}
	c.items = []ChatItem{
		{ID: remoteRowPrefix + "0000000000000001", DocID: "0000000000000001", Kind: ChatAssistant, Text: "older persisted reply"},
		{ID: "as:as:agy:engine-3:0:0", Kind: ChatAssistant, Text: "pushed", ReplyTo: "1111111111111111"},
		{ID: "as:as:agy:engine-3:1:0", Kind: ChatAssistant, Text: "streaming", ReplyTo: "2222222222222222"},
		{ID: "notice:3", Kind: ChatNotice, Text: "local notice"},
		{ID: outboxItemPrefix + "abc", DocID: outboxItemPrefix + "abc", Kind: ChatUser, Text: "unsent"},
	}
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	link := &remoteChatLink{
		app:      a,
		chatID:   chatID,
		state:    remoteChatOnline,
		liveRows: map[string]map[string]bool{chatID: {"as:as:agy:engine-3:0:0": true}},
	}

	link.applyChatData(chatID, 2, []remote.ChatItem{
		{ID: "2222222222222222", Kind: "user", Text: "later turn"},
		{ID: "3333333333333333", ReplyTo: "1111111111111111", Kind: "assistant", Text: "pushed"},
		{ID: "as:as:agy:engine-3:1:0", ReplyTo: "2222222222222222", Kind: "assistant", Text: "streaming more"},
	}, true)

	if link.liveRows[chatID]["as:as:agy:engine-3:0:0"] {
		t.Fatal("retired stream row stayed in liveRows after truncated snapshot")
	}

	byID := make(map[string]ChatItem, len(c.items))
	for _, row := range c.items {
		byID[row.ID] = row
	}
	if _, retiredKept := byID["as:as:agy:engine-3:0:0"]; retiredKept {
		t.Fatalf("retired stream row stayed after truncated snapshot: %+v", c.items)
	}
	wantIDs := []string{
		remoteRowPrefix + "0000000000000001",
		remoteRowPrefix + "2222222222222222",
		remoteRowPrefix + "3333333333333333",
		"as:as:agy:engine-3:1:0",
		"notice:3",
		outboxItemPrefix + "abc",
	}
	if len(c.items) != len(wantIDs) {
		t.Fatalf("len(c.items) = %d, want %d: %+v", len(c.items), len(wantIDs), c.items)
	}
	for _, id := range wantIDs {
		if _, ok := byID[id]; !ok {
			t.Fatalf("missing expected row %q in %+v", id, c.items)
		}
	}
	if got := byID["as:as:agy:engine-3:1:0"].Text; got != "streaming more" {
		t.Fatalf("active stream row text = %q, want %q", got, "streaming more")
	}
}
