package app

import (
	"testing"

	"jijm/internal/remote"
)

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

func TestRemoteChatDeltaWaitsForTheThreadItBuildsOn(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1", appliedVersions: map[string]uint64{"c1": 41}}

	link.applyChatDeltaData("c1", 41, 42, []remote.ChatItem{{ID: "new", Kind: "user", Text: "after restart"}}, nil, false, false)
	if len(chat.items) != 0 {
		t.Fatalf("the delta was merged onto an empty thread: %+v", chat.items)
	}
	if link.hasVersion {
		t.Fatal("an unapplied delta advanced the projection version")
	}
}

func TestRemoteChatWindowKeepsCachedHistory(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"

	chat.items = []ChatItem{{ID: remoteRowPrefix + "old", DocID: "old", Kind: ChatUser, Text: "from yesterday"}}
	chat.touchItems()
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1"}

	link.applyChatData("c1", 50, []remote.ChatItem{{ID: "new", Kind: "user", Text: "today"}}, true)
	if len(chat.items) != 2 || chat.items[0].Text != "from yesterday" || chat.items[1].Text != "today" {
		t.Fatalf("thread = %+v, want the cached row kept before the window", chat.items)
	}
}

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

func TestRemoteChatSnapshotClearsRestoredHistoryNotice(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	chat.items = []ChatItem{{ID: "notice:1", Kind: ChatNotice, Text: historyNotice}}
	chat.touchItems()
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1"}

	link.applyChatData("c1", 50, []remote.ChatItem{{ID: "new", Kind: "user", Text: "today"}}, true)
	if len(chat.items) != 1 || chat.items[0].Text != "today" {
		t.Fatalf("thread = %+v, want the restored-history notice replaced by live rows", chat.items)
	}
}

func TestRemoteChatDeltaClearsRestoredHistoryNotice(t *testing.T) {
	a := New("")
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	chat.items = []ChatItem{{ID: "notice:1", Kind: ChatNotice, Text: historyNotice}}
	chat.touchItems()
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1", version: 50, hasVersion: true, snapshot: remote.ChatSnapshot{Version: 50}}

	link.applyChatDeltaData("c1", 50, 51, []remote.ChatItem{{ID: "new", Kind: "user", Text: "today"}}, nil, false, false)
	if len(chat.items) != 1 || chat.items[0].Text != "today" {
		t.Fatalf("thread = %+v, want the restored-history notice replaced by live rows", chat.items)
	}
}
