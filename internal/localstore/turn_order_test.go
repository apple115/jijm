package localstore

import (
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func TestSyncVVUsesIndexForColdChats(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	chat := core.Chat{ID: "c1", Title: "cold", Created: 1000, Updated: 1000}
	if err := svc.CreateChatRow(chat); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if _, err := svc.AppendChatItem(chat.ID, core.ChatItem{Kind: core.ChatUser, Text: "hello"}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	devID := svc.DeviceID()
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenService(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	vv, err := reopened.SyncVV("chat-" + chat.ID)
	if err != nil {
		t.Fatalf("SyncVV: %v", err)
	}
	if vv[devID] == 0 {
		t.Fatalf("SyncVV = %v, want non-zero %s seq", vv, devID)
	}
	reopened.mu.Lock()
	loaded := reopened.chats[chat.ID] != nil
	reopened.mu.Unlock()
	if loaded {
		t.Fatalf("SyncVV loaded cold chat %s into memory, want index-only read", chat.ID)
	}
}

func TestLoadChatItemsGroupsRepliesUnderOwningUserTurn(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer svc.Close()

	chatID := "turn1"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "agent", Created: 1000, Updated: 1000}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}

	// Simulate concurrent CRDT ops:
	// t=1000: Mac sends User M1
	// t=1001: Host starts M1 -> Tool 1 (reply_to=M1)
	// t=1003: Mac sends User M2 BEFORE receiving Host's outputs
	// t=1005: Host continues M1 -> Tool 2 (reply_to=M1)
	// t=1008: Host finishes M1 -> Assistant Reply 1 (reply_to=M1)
	// t=1010: Host executes M2 -> Assistant Reply 2 (reply_to=M2)
	makeAdd := func(device string, seq uint64, ms int64, id, kind string) doc.Op {
		op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, "item.add", map[string]any{
			"id": id, "kind": kind, "author": device, "created_ms": ms,
		})
		if err != nil {
			t.Fatalf("NewOp item.add %s: %v", id, err)
		}
		return op
	}
	makeText := func(device string, seq uint64, ms int64, id, text string) doc.Op {
		op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, "item.text", map[string]any{
			"id": id, "device": device, "seq": uint64(1), "hlc": doc.HLC{MS: ms}, "text": text,
		})
		if err != nil {
			t.Fatalf("NewOp item.text %s: %v", id, err)
		}
		return op
	}
	makeReplyTo := func(device string, seq uint64, ms int64, id, replyTo string) doc.Op {
		op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, "item.field", map[string]any{
			"id": id, "field": "reply_to", "value": replyTo,
		})
		if err != nil {
			t.Fatalf("NewOp item.field %s: %v", id, err)
		}
		return op
	}

	macOps := []doc.Op{
		makeAdd("mac", 1, 1000, "m1", "user"),
		makeText("mac", 2, 1000, "m1", "first question"),
		makeAdd("mac", 3, 1003, "m2", "user"),
		makeText("mac", 4, 1003, "m2", "second question"),
	}
	hostOps := []doc.Op{
		makeAdd("host", 1, 1001, "t1", "tool"),
		makeReplyTo("host", 2, 1001, "t1", "m1"),
		makeAdd("host", 3, 1005, "t2", "tool"),
		makeReplyTo("host", 4, 1005, "t2", "m1"),
		makeAdd("host", 5, 1008, "r1", "assistant"),
		makeText("host", 6, 1008, "r1", "first answer"),
		makeReplyTo("host", 7, 1008, "r1", "m1"),
		makeAdd("host", 8, 1010, "r2", "assistant"),
		makeText("host", 9, 1010, "r2", "second answer"),
		makeReplyTo("host", 10, 1010, "r2", "m2"),
	}

	if err := svc.SyncApply("chat-"+chatID, macOps); err != nil {
		t.Fatalf("SyncApply mac: %v", err)
	}
	if err := svc.SyncApply("chat-"+chatID, hostOps); err != nil {
		t.Fatalf("SyncApply host: %v", err)
	}

	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	wantIDs := []string{"m1", "t1", "t2", "r1", "m2", "r2"}
	if len(items) != len(wantIDs) {
		t.Fatalf("len(items) = %d, want %d", len(items), len(wantIDs))
	}
	for i, want := range wantIDs {
		if items[i].DocID != want {
			got := make([]string, len(items))
			for j, it := range items {
				got[j] = it.DocID
			}
			t.Fatalf("LoadChatItems order = %v, want %v", got, wantIDs)
		}
	}
	if items[1].ReplyTo != "m1" || items[5].ReplyTo != "m2" {
		t.Fatalf("ReplyTo fields not preserved: t1=%q r2=%q", items[1].ReplyTo, items[5].ReplyTo)
	}
}

func TestLoadChatItemsPreservesLegacyOrderWithoutReplyTo(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer svc.Close()

	chatID := "legacy"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "legacy", Created: 1000, Updated: 1000}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	id1, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "u1", Time: time.UnixMilli(1000)})
	if err != nil {
		t.Fatalf("AppendChatItem u1: %v", err)
	}
	id2, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatAssistant, Text: "a1", Time: time.UnixMilli(1001)})
	if err != nil {
		t.Fatalf("AppendChatItem a1: %v", err)
	}
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 2 || items[0].DocID != id1 || items[1].DocID != id2 {
		t.Fatalf("legacy order mismatch: got %+v", items)
	}
}
