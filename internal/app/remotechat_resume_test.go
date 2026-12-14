package app

import (
	"path/filepath"
	"testing"

	"jijm/internal/remote"
)

// A restart holds the cached projection version but not the rows that
// version names. Resuming from it makes the host answer with a delta, which
// lands on an empty thread; the loss is then written back over the cache.
// A cold start must ask for the full projection instead.
func TestRemoteChatColdStartAsksForTheFullProjection(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.setVersion(projectionChatVersionPrefix+"c1", 42)

	a := New("")
	a.projection = store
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
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	old := ChatItem{ID: remoteRowPrefix + "old", DocID: "old", Kind: ChatUser, Text: "from yesterday"}
	if !store.writeChatItems("c1", []ChatItem{old}) {
		t.Fatal("could not seed the cache")
	}

	a := New("")
	a.projection = store
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
	a.chats = []*chatState{chat}
	link := &remoteChatLink{app: a, chatID: "c1"}

	link.applyChatData("c1", 50, []remote.ChatItem{{ID: "new", Kind: "user", Text: "today"}}, true)
	if len(chat.items) != 2 || chat.items[0].Text != "from yesterday" || chat.items[1].Text != "today" {
		t.Fatalf("thread = %+v, want the cached row kept before the window", chat.items)
	}
}

// The cache repair drops the versions a cold start cannot trust while it
// keeps the rows, so the next open asks for the full projection once.
func TestProjectionCacheDropsVersionsFromTheBrokenResume(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	store, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !store.writeChatItems("c1", []ChatItem{{ID: remoteRowPrefix + "1", DocID: "1", Kind: ChatUser, Text: "kept"}}) {
		t.Fatal("could not seed the cache")
	}
	store.setVersion(projectionChatVersionPrefix+"c1", 41)
	store.setVersion(projectionChatRepairKey, 0)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.ChatVersion("c1"); got != 0 {
		t.Fatalf("cached version = %d, want it dropped so the next open is full", got)
	}
	items, err := reopened.LoadChatItems("c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Text != "kept" {
		t.Fatalf("rows = %+v, want the cached rows kept", items)
	}
}

// The rows hydrated from the cache and the rows the host sends name the same
// documents. A projection merging onto them must replace, never double, them.
func TestRemoteChatWindowReplacesHydratedRows(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if !store.writeChatItems("c1", []ChatItem{{ID: remoteRowPrefix + "1", DocID: "1", Kind: ChatUser, Text: "hello"}}) {
		t.Fatal("could not seed the cache")
	}

	a := New("")
	a.projection = store
	chat := newChatState("restored", "p1")
	chat.meta.ID = "c1"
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
func TestProjectionCacheRepairDropsStaleStreamRows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	store, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !store.writeChatItems("c1", []ChatItem{
		{ID: remoteRowPrefix + "1", DocID: "1", Kind: ChatUser, Text: "kept"},
		{ID: "as:as:agy:engine-3:0:0", Kind: ChatAssistant, Text: "stale stream"},
		{ID: outboxItemPrefix + "2", DocID: outboxItemPrefix + "2", Kind: ChatUser, Text: "unsent"},
	}) {
		t.Fatal("could not seed the cache")
	}
	store.setVersion(projectionChatVersionPrefix+"c1", 41)
	store.setVersion(projectionChatRepairKey, 1)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.ChatVersion("c1"); got != 0 {
		_ = reopened.Close()
		t.Fatalf("cached version = %d, want 0 after v2 repair", got)
	}
	if got := reopened.version(projectionChatRepairKey); got != 2 {
		_ = reopened.Close()
		t.Fatalf("repair version = %d, want 2", got)
	}
	items, err := reopened.LoadChatItems("c1")
	if err != nil {
		_ = reopened.Close()
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != remoteRowPrefix+"1" || items[1].ID != outboxItemPrefix+"2" {
		_ = reopened.Close()
		t.Fatalf("repaired rows = %+v, want remote:1 and outbox:2 without stale stream row", items)
	}

	reopened.setVersion(projectionChatVersionPrefix+"c1", 50)
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	reopened2, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened2.Close()
	if got := reopened2.ChatVersion("c1"); got != 50 {
		t.Fatalf("version after second open = %d, want 50 (repair must run only once)", got)
	}
}
