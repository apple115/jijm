package app

import (
	"testing"

	"jijm/internal/remote"
)

// The resume cursor lives only in memory now: a cold start holds no
// cursor and must ask for the full projection (a delta built on rows
// the thread never loaded would replace the conversation with the
// delta alone). Once rows load and a version applies, later opens in
// the same process resume from it.
func TestRemoteChatColdStartAsksForTheFullProjection(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a}
	if got := link.resumeHaveVersion("c1"); got != 0 {
		t.Fatalf("cold start asked to resume from version %d, want the full projection", got)
	}

	chat.items = []ChatItem{{ID: remoteRowPrefix + "1", DocID: "1", Kind: ChatUser, Text: "hello"}}
	chat.touchItems()
	link.noteChatRows("c1", true)
	link.recordAppliedVersion("c1", 42)
	if got := link.resumeHaveVersion("c1"); got != 42 {
		t.Fatalf("a loaded thread resumed from %d, want 42", got)
	}
}

// A delta is built on the rows its base version names. Applied to a thread
// that never loaded them, it replaces the conversation with the delta alone
// and persists that; the host then answers later opens from the loss.
func TestRemoteChatDeltaWaitsForTheThreadItBuildsOn(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1", appliedVersions: map[string]uint64{"c1": 41}}

	link.applyChatDeltaData("c1", 41, 42, []remote.ChatItem{{ID: "new", Kind: "user", Text: "after restart"}}, nil, false)
	if len(chat.items) != 0 {
		t.Fatalf("the delta was merged onto an empty thread: %+v", chat.items)
	}
	if link.hasVersion {
		t.Fatal("an unapplied delta advanced the projection version")
	}
}

// The host serves only a window of the thread. A window merged onto a cold
// thread must keep the cached rows outside it, or every restart would trim
// the conversation to the host's last 200 rows.
func TestRemoteChatWindowKeepsCachedHistory(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	// The thread already holds the document rows loaded at open; a
	// truncated live window must not trim rows outside it.
	chat.items = []ChatItem{{ID: remoteRowPrefix + "old", DocID: "old", Kind: ChatUser, Text: "from yesterday"}}
	chat.touchItems()
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1"}

	link.applyChatData("c1", 50, []remote.ChatItem{{ID: "new", Kind: "user", Text: "today"}}, true)
	if len(chat.items) != 2 || chat.items[0].Text != "from yesterday" || chat.items[1].Text != "today" {
		t.Fatalf("thread = %+v, want the cached row kept before the window", chat.items)
	}
}

// The cache repair drops the versions a cold start cannot trust while it
// keeps the rows, so the next open asks for the full projection once.
func TestRemoteChatWindowReplacesHydratedRows(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	chat.items = []ChatItem{{ID: remoteRowPrefix + "1", DocID: "1", Kind: ChatUser, Text: "hello"}}
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1"}

	link.applyChatData("c1", 50, []remote.ChatItem{{ID: "1", Kind: "user", Text: "hello"}}, true)
	if len(chat.items) != 1 || chat.items[0].Text != "hello" {
		t.Fatalf("thread = %+v, want one row for a document both sides name", chat.items)
	}
}

// The v2 repair drops stale ephemeral stream rows (as:…, empty DocID) and
// resets cached chat versions once so older polluted caches heal on open,
// while leaving persisted rows, outbox rows, and subsequent versions intact.
