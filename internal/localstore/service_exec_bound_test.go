package localstore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func seedExecBoundDevice(t *testing.T, dir, deviceID string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, localDocsDeviceFile), []byte(deviceID), 0o600); err != nil {
		t.Fatalf("seed device file: %v", err)
	}
}

func seedExecBoundWorkspaceID(t *testing.T, dir, workspaceID string) {
	t.Helper()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore(%q): %v", dir, err)
	}
	if err := store.SaveWorkspace(doc.NewWorkspace(workspaceID, 1762764000000)); err != nil {
		t.Fatalf("seed workspace %q: %v", dir, err)
	}
}

func flushExecBound(t *testing.T, svc *Service) {
	t.Helper()
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
}

func openExecBoundPair(t *testing.T) (a, b *Service, idA, idB string) {
	t.Helper()
	idA, idB = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	dirA, dirB := t.TempDir(), t.TempDir()
	seedExecBoundDevice(t, dirA, idA)
	var err error
	a, err = OpenService(dirA)
	if err != nil {
		t.Fatalf("open A: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	seedExecBoundDevice(t, dirB, idB)
	seedExecBoundWorkspaceID(t, dirB, a.WorkspaceID())
	b, err = OpenService(dirB)
	if err != nil {
		t.Fatalf("open B: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if a.DeviceID() != idA || b.DeviceID() != idB {
		t.Fatalf("device ids = %q/%q, want %q/%q", a.DeviceID(), b.DeviceID(), idA, idB)
	}
	return a, b, idA, idB
}

func syncSnapshotTo(t *testing.T, src, dst *Service, docID string) doc.VV {
	t.Helper()
	flushExecBound(t, src)
	data, vv, err := src.SyncSnapshot(docID)
	if err != nil {
		t.Fatalf("SyncSnapshot(%s): %v", docID, err)
	}
	if err := dst.SyncImportSnapshot(docID, data); err != nil {
		t.Fatalf("SyncImportSnapshot(%s): %v", docID, err)
	}
	flushExecBound(t, dst)
	return vv
}

func syncDeltaTo(t *testing.T, src, dst *Service, docID string, vv doc.VV) {
	t.Helper()
	flushExecBound(t, src)
	ops, complete, err := src.SyncOpsSince(docID, vv)
	if err != nil {
		t.Fatalf("SyncOpsSince(%s): %v", docID, err)
	}
	if !complete {
		t.Fatalf("SyncOpsSince(%s) incomplete after snapshot", docID)
	}
	if err := dst.SyncApply(docID, ops); err != nil {
		t.Fatalf("SyncApply(%s): %v", docID, err)
	}
	flushExecBound(t, dst)
}

func TestChatExecBoundOnlyOnBoundHost(t *testing.T) {
	a, b, _, idB := openExecBoundPair(t)
	const chatID = "5a6d2c91"
	if err := a.CreateChatRow(core.Chat{
		ID: chatID, Title: "bound chat", HostID: idB,
		Created: 1762764001, Updated: 1762764001000,
	}); err != nil {
		t.Fatalf("CreateChatRow on A: %v", err)
	}
	if meta, ok := a.ChatMeta(chatID); !ok || meta.HostID != idB {
		t.Fatalf("A chat row = %+v ok=%v, want HostID %q", meta, ok, idB)
	}

	item1, err := a.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "run me on B (snapshot)", ExecState: "queued",
		Time: time.UnixMilli(1762764002000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem 1 on A: %v", err)
	}

	flushExecBound(t, b)
	bOps, complete, err := b.SyncOpsSince(SyncWorkspaceDoc, doc.VV{})
	if err != nil || !complete {
		t.Fatalf("B workspace ops: complete=%v err=%v", complete, err)
	}
	if err := a.SyncApply(SyncWorkspaceDoc, bOps); err != nil {
		t.Fatalf("apply B workspace ops on A: %v", err)
	}
	syncSnapshotTo(t, a, b, SyncWorkspaceDoc)
	chatVV := syncSnapshotTo(t, a, b, "chat-"+chatID)

	if meta, ok := b.ChatMeta(chatID); !ok || meta.HostID != idB {
		t.Fatalf("B chat row after sync = %+v ok=%v, want HostID %q", meta, ok, idB)
	}

	item2, err := a.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "run me on B (delta)", ExecState: "queued",
		Time: time.UnixMilli(1762764003000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem 2 on A: %v", err)
	}
	syncDeltaTo(t, a, b, "chat-"+chatID, chatVV)

	aItems, aBound, err := a.ChatExecCandidates(chatID)
	if err != nil {
		t.Fatalf("A ChatExecCandidates: %v", err)
	}
	if aBound || len(aItems) != 0 {
		t.Fatalf("A ChatExecCandidates = %d items bound=%v, want 0/false", len(aItems), aBound)
	}
	for _, id := range a.ExecChatIDs() {
		if id == chatID {
			t.Fatalf("A ExecChatIDs contains the other host's chat %s", chatID)
		}
	}
	if _, _, ok, err := a.ClaimChatExec(chatID, item1, 1); err != nil || ok {
		t.Fatalf("A ClaimChatExec = ok=%v err=%v, want false/nil", ok, err)
	}

	bItems, bBound, err := b.ChatExecCandidates(chatID)
	if err != nil {
		t.Fatalf("B ChatExecCandidates: %v", err)
	}
	if !bBound || len(bItems) != 2 {
		t.Fatalf("B ChatExecCandidates = %d items bound=%v, want 2/true (%+v)", len(bItems), bBound, bItems)
	}
	seen := map[string]string{}
	for _, it := range bItems {
		seen[it.ItemID] = it.Text
	}
	if seen[item1] != "run me on B (snapshot)" || seen[item2] != "run me on B (delta)" {
		t.Fatalf("B candidates = %+v, want items %q and %q", bItems, item1, item2)
	}
	found := false
	for _, id := range b.ExecChatIDs() {
		if id == chatID {
			found = true
		}
	}
	if !found {
		t.Fatalf("B ExecChatIDs lacks its bound chat %s", chatID)
	}

	if _, _, ok, err := b.ClaimChatExec(chatID, item1, 1); err != nil || !ok {
		t.Fatalf("B ClaimChatExec = ok=%v err=%v, want true/nil", ok, err)
	}
	if _, _, ok, err := b.ClaimChatExec(chatID, item1, 1); err != nil || ok {
		t.Fatalf("B second ClaimChatExec = ok=%v err=%v, want false/nil", ok, err)
	}
	if _, _, ok, err := a.ClaimChatExec(chatID, item1, 1); err != nil || ok {
		t.Fatalf("A ClaimChatExec after B claim = ok=%v err=%v, want false/nil", ok, err)
	}

	bItems, bBound, err = b.ChatExecCandidates(chatID)
	if err != nil {
		t.Fatalf("B ChatExecCandidates after claim: %v", err)
	}
	if !bBound || len(bItems) != 1 || bItems[0].ItemID != item2 {
		t.Fatalf("B candidates after claim = %+v bound=%v, want only %q", bItems, bBound, item2)
	}
}

func TestChatExecOwnAuthoredQueuedDeposit(t *testing.T) {
	_, b, _, idB := openExecBoundPair(t)
	const chatID = "5a6d2c92"
	if err := b.CreateChatRow(core.Chat{
		ID: chatID, Title: "local chat", HostID: idB,
		Created: 1762764001, Updated: 1762764001000,
	}); err != nil {
		t.Fatalf("CreateChatRow on B: %v", err)
	}

	historyID, err := b.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "old history",
		Time: time.UnixMilli(1762764002000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem history: %v", err)
	}
	depositID, err := b.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "desktop send", ExecState: "queued",
		Time: time.UnixMilli(1762764003000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem deposit: %v", err)
	}

	items, bound, err := b.ChatExecCandidates(chatID)
	if err != nil {
		t.Fatalf("B ChatExecCandidates: %v", err)
	}
	if !bound || len(items) != 1 || items[0].ItemID != depositID {
		t.Fatalf("B candidates = %+v bound=%v, want only queued deposit %q", items, bound, depositID)
	}
	if _, _, ok, err := b.ClaimChatExec(chatID, historyID, 1); err != nil || ok {
		t.Fatalf("B claim history = ok=%v err=%v, want false/nil", ok, err)
	}
	if _, _, ok, err := b.ClaimChatExec(chatID, depositID, 1); err != nil || !ok {
		t.Fatalf("B claim deposit = ok=%v err=%v, want true/nil", ok, err)
	}

	if _, ok, err := b.ChatExecItem(chatID, depositID); err != nil || ok {
		t.Fatalf("B ChatExecItem(deposit after claim) ok=%v err=%v, want false/nil", ok, err)
	}
	if state, exists, err := b.ChatItemExec(chatID, depositID); err != nil || !exists || state != "running" {
		t.Fatalf("B ChatItemExec(deposit) = %q exists=%v err=%v, want running", state, exists, err)
	}
}

func TestChatIndexHasPendingExecForQueuedOwnAuthored(t *testing.T) {
	const deviceID = "bbbbbbbbbbbbbbbb"
	chat := doc.NewChatDoc("5a6d2c92")
	chat.Items["item1"] = &doc.Item{
		Kind: "user", Author: deviceID,
		Exec: &doc.Exec{State: "queued"},
	}
	entry := BuildChatIndexEntry(chat, nil, nil)
	if !entry.HasQueuedExec {
		t.Fatalf("entry HasQueuedExec = false for a queued deposit")
	}
	if !entry.HasPendingExecFor() {
		t.Fatalf("HasPendingExecFor() = false for a queued own-authored deposit")
	}

	chat.Items["item1"].Exec = nil
	entry = BuildChatIndexEntry(chat, nil, nil)
	if entry.HasPendingExecFor() {
		t.Fatalf("HasPendingExecFor() = true for unqueued own-authored history")
	}
}

func TestChatExecUnstampedDepositNeverClaimed(t *testing.T) {
	a, b, _, idB := openExecBoundPair(t)
	const chatID = "5a6d2c93"
	row := core.Chat{
		ID: chatID, Title: "bound chat", HostID: idB,
		Created: 1762764001, Updated: 1762764001000,
	}
	if err := a.CreateChatRow(row); err != nil {
		t.Fatalf("CreateChatRow on A: %v", err)
	}
	if err := b.CreateChatRow(row); err != nil {
		t.Fatalf("CreateChatRow on B: %v", err)
	}
	itemID, err := a.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "unstamped deposit",
		Time: time.UnixMilli(1762764002000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem on A: %v", err)
	}
	syncSnapshotTo(t, a, b, "chat-"+chatID)

	items, bound, err := b.ChatExecCandidates(chatID)
	if err != nil {
		t.Fatalf("B ChatExecCandidates: %v", err)
	}
	if !bound || len(items) != 0 {
		t.Fatalf("B candidates = %+v bound=%v, want none for an unstamped deposit", items, bound)
	}
	if _, _, ok, err := b.ClaimChatExec(chatID, itemID, 1); err != nil || ok {
		t.Fatalf("B claim unstamped deposit = ok=%v err=%v, want false/nil", ok, err)
	}
}
