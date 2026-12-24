package app

import (
	"testing"
	"time"

	"jijm/internal/doc"
)

// newChatDocsHarness builds an App whose active chat is backed by a real
// local document service on a temporary directory.
func newChatDocsHarness(t *testing.T) (*App, *localDocsService, *chatState, string) {
	t.Helper()
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	c := &chatState{meta: Chat{
		ID:        "9f8e7d6c",
		Title:     "doc chat",
		SessionID: "session-1",
		Created:   1762764000,
		Updated:   1762764000000,
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	return a, svc, c, dir
}

func loadChatDocItems(t *testing.T, svc *localDocsService, chatID string) []ChatItem {
	t.Helper()
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s): %v", chatID, err)
	}
	return items
}

func readChatOpsFile(t *testing.T, dir, chatID string) []doc.Op {
	t.Helper()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	ops, err := store.ReadChatOps(chatID)
	if err != nil {
		t.Fatalf("ReadChatOps: %v", err)
	}
	return ops
}

func chatDocItemForTest(t *testing.T, svc *localDocsService, chatID, itemID string) *doc.Item {
	t.Helper()
	chat, err := svc.ChatDoc(chatID)
	if err != nil {
		t.Fatalf("chat document %s is not loaded: %v", chatID, err)
	}
	item := chat.Items[itemID]
	if item == nil {
		t.Fatalf("item %s is not in chat document %s", itemID, chatID)
	}
	return item
}

func waitChatDocPost(t *testing.T, posted <-chan func()) {
	t.Helper()
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the document replay never posted its result")
	}
}

// TestSyncAppliedChatOpsRefreshOpenProjection covers the visible half of host
// execution: a host's assistant reply and item.exec state arrive as document
// ops, but an open conversation was built once from that document and sync
// never re-read it. The row stayed on 待同步 until the app restarted.
func TestSyncAppliedChatOpsRefreshOpenProjection(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	chatID := c.meta.ID
	writeLocalChats(t, svc, []Chat{{
		ID: chatID, Title: c.meta.Title, Created: c.meta.Created, Updated: c.meta.Updated,
	}})

	const phone = "aaaaaaaaaaaaaaaa"
	const itemID = "1234567890abcdef"
	now := time.Now().UnixMilli()
	apply := func(ops []doc.Op) {
		t.Helper()
		if err := svc.SyncApply("chat-"+chatID, ops); err != nil {
			t.Fatalf("apply chat ops: %v", err)
		}
	}
	apply([]doc.Op{
		mustChatOp(t, chatID, phone, 1, now, "item.add", map[string]any{
			"id": itemID, "kind": "user", "author": phone, "created_ms": now,
		}),
		mustChatOp(t, chatID, phone, 2, now+1, "item.text", map[string]any{
			"id": itemID, "device": phone, "seq": uint64(1), "text": "from the phone",
		}),
	})

	// The selection path installs the document rows into the projection.
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	c.items = items
	c.touchItems()
	a.chat = c.items

	ui := newTestUILoop(a)
	t.Cleanup(ui.stop)
	svc.SetDocumentChangeHook(a.onLocalDocumentChanged)

	// The host finishes the turn: a new assistant row plus the item's exec
	// state. These are exactly the ops a sync push delivers.
	apply([]doc.Op{
		mustChatOp(t, chatID, phone, 3, now+2, "item.add", map[string]any{
			"id": "abcdef1234567890", "kind": "assistant", "author": svc.DeviceID(), "created_ms": now + 2,
		}),
		mustChatOp(t, chatID, phone, 4, now+3, "item.text", map[string]any{
			"id": "abcdef1234567890", "device": phone, "seq": uint64(1), "text": "reply from host",
		}),
		mustChatOp(t, chatID, svc.DeviceID(), 1, now+4, "item.exec", map[string]any{
			"item_id": itemID, "state": "done", "host_id": svc.DeviceID(), "attempt": 1,
		}),
	})

	deadline := time.Now().Add(2 * time.Second)
	for {
		var (
			assistant bool
			execState string
		)
		ui.do(t, func() {
			c := a.chatByID(chatID)
			if c == nil {
				return
			}
			for _, it := range c.items {
				if it.DocID == "abcdef1234567890" && it.Kind == ChatAssistant && it.Text == "reply from host" {
					assistant = true
				}
				if it.DocID == itemID {
					execState = it.ExecState
				}
			}
			// The refresh must not disturb the selection or replace the
			// mirrored slice with a copy the list no longer draws.
			if a.activeChatID != chatID {
				t.Errorf("active chat = %q, want %q", a.activeChatID, chatID)
			}
			if !sameChatItems(a.chat, c.items) {
				t.Error("the active mirror was not refreshed")
			}
		})
		if assistant && execState == "done" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("projection did not refresh: assistant=%v exec=%q", assistant, execState)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func mustChatOp(t *testing.T, chatID, device string, seq uint64, ms int64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, typ, payload)
	if err != nil {
		t.Fatal(err)
	}
	return op
}

func TestChatDocPendingPermissionExpires(t *testing.T) {
	a, svc, c, dir := newChatDocsHarness(t)

	a.appendChatItem(c, ChatItem{
		ID: permissionCardID(c.generation, 7), Kind: ChatPermission,
		ToolName: "Bash", ToolDetail: "rm -rf /tmp/x",
		PermissionID: 7, PermissionState: permissionPending, PermissionNote: "needs approval",
	})
	a.appendChatItem(c, ChatItem{
		ID: permissionCardID(c.generation, 8), Kind: ChatPermission,
		ToolName: "Bash", ToolDetail: "ls",
		PermissionID: 8, PermissionState: permissionAllowed,
	})

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	loaded := loadChatDocItems(t, reopened, c.meta.ID)
	if len(loaded) != 2 {
		t.Fatalf("loaded rows = %d, want 2", len(loaded))
	}
	if loaded[0].PermissionState != permissionExpired {
		t.Fatalf("pending card after restart = %q, want %q", loaded[0].PermissionState, permissionExpired)
	}
	if loaded[0].PermissionID != 7 || loaded[0].PermissionNote != "needs approval" {
		t.Fatalf("pending card fields = %+v", loaded[0])
	}
	if loaded[1].PermissionState != permissionAllowed {
		t.Fatalf("settled card after restart = %q, want %q", loaded[1].PermissionState, permissionAllowed)
	}
}

func TestChatDocRunCardsNotPersisted(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)

	a.appendChatItem(c, ChatItem{ID: "run:abc", Kind: ChatRun, RunID: "abc"})
	if c.items[0].DocID != "" {
		t.Fatalf("run card gained a DocID: %q", c.items[0].DocID)
	}
	loaded := loadChatDocItems(t, svc, c.meta.ID)
	if len(loaded) != 0 {
		t.Fatalf("run card reached the chat document: %+v", loaded)
	}
}

// TestChatDocHistoryNotSyncedNotice covers spec §3/§7.3: a host-bound chat
// whose workspace row (session already stamped) is present but whose chat
// document has not landed locally shows “尚未同步到本机” in the thread
// instead of a silent blank, and a later replay replaces the notice once
// the document arrives.
func TestChatDocHistoryNotSyncedNotice(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	c.meta.HostID = "fedcba9876543210"
	if err := svc.CreateChatRow(c.meta); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }

	a.replayChatDocHistory(c)
	waitChatDocPost(t, posted)
	if len(c.items) != 1 || c.items[0].Kind != ChatNotice || c.items[0].Text != notSyncedNotice {
		t.Fatalf("thread = %+v, want the single not-synced notice", c.items)
	}

	// The document lands (sync) and the next open replays successfully:
	// the notice is replaced by the real rows.
	if _, err := svc.AppendChatItem(c.meta.ID, ChatItem{
		Kind: ChatUser, Time: time.Now(), Text: "synced hello",
	}); err != nil {
		t.Fatal(err)
	}
	a.replayChatDocHistory(c)
	waitChatDocPost(t, posted)
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "synced hello" {
		t.Fatalf("thread after sync = %+v, want the synced row without the notice", c.items)
	}
}
