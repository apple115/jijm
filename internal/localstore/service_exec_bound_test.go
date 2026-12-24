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

// seedExecBoundDevice pins a service directory to one device id before it
// opens, the same 16-hex file loadOrCreateDeviceID reads.
func seedExecBoundDevice(t *testing.T, dir, deviceID string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, localDocsDeviceFile), []byte(deviceID), 0o600); err != nil {
		t.Fatalf("seed device file: %v", err)
	}
}

// seedExecBoundWorkspaceID gives a fresh directory the workspace identity a
// paired device would already hold, so the snapshot handshake is accepted
// as the same workspace (mirrors the app syncstore tests).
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

// openExecBoundPair opens two services with fixed device ids sharing one
// workspace identity: a is the client device that authors messages, b is
// the host the chat is bound to.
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

// syncSnapshotTo pushes one document snapshot from src to dst.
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

// syncDeltaTo pushes the ops src has since vv to dst.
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

// TestChatExecBoundOnlyOnBoundHost is the cross-device claim contract: a
// chat bound to host b, with a user item authored on device a and synced to
// both libraries, is runnable only on b. Device a must never see it as a
// candidate, must not be able to claim it, and b claims it exactly once.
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
		Kind: core.ChatUser, Text: "run me on B (snapshot)",
		Time: time.UnixMilli(1762764002000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem 1 on A: %v", err)
	}

	// First-sync handshake: B's own workspace ops go to A first, then A's
	// workspace and chat snapshots land on B (the way the sync engine's
	// first session delivers them).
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

	// The binding itself must survive the sync: B reads HostID=b, not the
	// empty legacy value that would make every device "bound".
	if meta, ok := b.ChatMeta(chatID); !ok || meta.HostID != idB {
		t.Fatalf("B chat row after sync = %+v ok=%v, want HostID %q", meta, ok, idB)
	}

	// A second item arrives by incremental delta, the steady-state path.
	item2, err := a.AppendChatItem(chatID, core.ChatItem{
		Kind: core.ChatUser, Text: "run me on B (delta)",
		Time: time.UnixMilli(1762764003000),
	})
	if err != nil {
		t.Fatalf("AppendChatItem 2 on A: %v", err)
	}
	syncDeltaTo(t, a, b, "chat-"+chatID, chatVV)

	// The authoring device does not own the chat: no candidates, not
	// bound, and the startup scan list excludes it.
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

	// The bound host sees both items as runnable candidates.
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

	// B claims exactly once; a second claim (or a claim from A) does not
	// start another turn for the same item.
	if _, _, ok, err := b.ClaimChatExec(chatID, item1, 1); err != nil || !ok {
		t.Fatalf("B ClaimChatExec = ok=%v err=%v, want true/nil", ok, err)
	}
	if _, _, ok, err := b.ClaimChatExec(chatID, item1, 1); err != nil || ok {
		t.Fatalf("B second ClaimChatExec = ok=%v err=%v, want false/nil", ok, err)
	}
	if _, _, ok, err := a.ClaimChatExec(chatID, item1, 1); err != nil || ok {
		t.Fatalf("A ClaimChatExec after B claim = ok=%v err=%v, want false/nil", ok, err)
	}
	// After the claim the item is running on B, so it leaves B's candidates
	// and A still sees nothing.
	bItems, bBound, err = b.ChatExecCandidates(chatID)
	if err != nil {
		t.Fatalf("B ChatExecCandidates after claim: %v", err)
	}
	if !bBound || len(bItems) != 1 || bItems[0].ItemID != item2 {
		t.Fatalf("B candidates after claim = %+v bound=%v, want only %q", bItems, bBound, item2)
	}
}
