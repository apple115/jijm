package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/blobstore"
)

func blobFilePath(svc *localDocsService, id string) string {
	return filepath.Join(svc.dir, "blobs", id)
}

// TestPruneOrphanBlobsRemovesUnreferenced covers the basic sweep: bytes no
// live chat document names are garbage and their budget comes back.
func TestPruneOrphanBlobsRemovesUnreferenced(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	data := []byte("an uploaded picture that never became a row")
	id, err := svc.putBlob(data)
	if err != nil {
		t.Fatalf("putBlob: %v", err)
	}
	result, err := svc.PruneOrphanBlobs(0)
	if err != nil {
		t.Fatalf("PruneOrphanBlobs: %v", err)
	}
	if result.Scanned != 1 || result.Removed != 1 || result.FreedBytes != int64(len(data)) {
		t.Fatalf("prune result = %+v, want one file of %d bytes", result, len(data))
	}
	if has, err := svc.blobStored(id); err != nil || has {
		t.Fatalf("orphan after prune = %v, %v, want gone", has, err)
	}
}

// TestPruneOrphanBlobsKeepsReferencedAndDeduplicates covers a blob named by
// two items: one reference is enough, and the duplicate never becomes a
// second chance to delete.
func TestPruneOrphanBlobsKeepsReferencedAndDeduplicates(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	data := []byte("a picture used twice")
	chatID := "aaaaaaaa"
	for _, text := range []string{"first", "second"} {
		if _, err := svc.AppendChatItem(chatID, ChatItem{
			Kind: ChatUser, Text: text,
			Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: data}},
		}); err != nil {
			t.Fatalf("AppendChatItem(%s): %v", text, err)
		}
	}
	id := blobstore.ID(data)
	result, err := svc.PruneOrphanBlobs(0)
	if err != nil {
		t.Fatalf("PruneOrphanBlobs: %v", err)
	}
	if result.Removed != 0 {
		t.Fatalf("prune removed %d, want a referenced blob kept", result.Removed)
	}
	if has, err := svc.blobStored(id); err != nil || !has {
		t.Fatalf("referenced blob after prune = %v, %v, want kept", has, err)
	}
}

// TestPruneOrphanBlobsPrunesDeletedChatBlobs covers the delete trigger: the
// workspace tombstone removes the document, the sweep then removes the bytes
// the document used to name.
func TestPruneOrphanBlobsPrunesDeletedChatBlobs(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	chatID := "aaaaaaaa"
	if err := svc.CreateChatRow(Chat{ID: chatID, Title: "with a picture"}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	data := []byte("a picture in a chat that gets deleted")
	if _, err := svc.AppendChatItem(chatID, ChatItem{
		Kind: ChatUser, Text: "pic",
		Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: data}},
	}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	id := blobstore.ID(data)
	// The delete sweep uses the production grace window. Age the file past it
	// so the trigger, not just an explicit hard sweep, is what is tested.
	old := time.Now().Add(-2 * blobOrphanGrace)
	if err := os.Chtimes(blobFilePath(svc, id), old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	writeLocalChats(t, svc, nil)
	if meta := svc.workspace.Chats[chatID]; meta == nil || !meta.Deleted {
		t.Fatalf("chat %s after delete = %+v, want a tombstone", chatID, meta)
	}
	if has, err := svc.blobStored(id); err != nil || has {
		t.Fatalf("deleted chat's blob = %v, %v, want pruned", has, err)
	}
}

// TestPruneOrphanBlobsKeepsRunningAndWaitingBlobs covers the in-use states:
// a row the host is executing and a row parked in waiting_blob both keep
// their bytes, even when nothing else references them.
func TestPruneOrphanBlobsKeepsRunningAndWaitingBlobs(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	chatID := "aaaaaaaa"
	runningData := []byte("a picture on a running row")
	waitingData := []byte("a picture on a waiting row")
	runningID, err := svc.AppendChatItem(chatID, ChatItem{
		Kind: ChatUser, Text: "running",
		Images: []ChatImage{{Name: "run.png", MediaType: "image/png", Data: runningData}},
	})
	if err != nil {
		t.Fatalf("AppendChatItem running: %v", err)
	}
	waitingID, err := svc.AppendChatItem(chatID, ChatItem{
		Kind: ChatUser, Text: "waiting",
		Images: []ChatImage{{Name: "wait.png", MediaType: "image/png", Data: waitingData}},
	})
	if err != nil {
		t.Fatalf("AppendChatItem waiting: %v", err)
	}
	if err := svc.SetChatItemExec(chatID, runningID, "running", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("SetChatItemExec running: %v", err)
	}
	if err := svc.SetChatItemExec(chatID, waitingID, "waiting_blob", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("SetChatItemExec waiting_blob: %v", err)
	}
	result, err := svc.PruneOrphanBlobs(0)
	if err != nil {
		t.Fatalf("PruneOrphanBlobs: %v", err)
	}
	if result.Removed != 0 {
		t.Fatalf("prune removed %d, want both in-use blobs kept", result.Removed)
	}
	for _, id := range []string{blobstore.ID(runningData), blobstore.ID(waitingData)} {
		if has, err := svc.blobStored(id); err != nil || !has {
			t.Fatalf("in-use blob %s after prune = %v, %v, want kept", id, has, err)
		}
	}
}

// TestPruneOrphanBlobsKeepsInFlightWrites covers the window between blob.put
// and the item.blob op: the marker, not only the file age, protects the bytes.
func TestPruneOrphanBlobsKeepsInFlightWrites(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	id, err := svc.putBlob([]byte("a picture whose row is still in flight"))
	if err != nil {
		t.Fatalf("putBlob: %v", err)
	}
	svc.mu.Lock()
	svc.blobWrites[id] = 1
	svc.mu.Unlock()
	if result, err := svc.PruneOrphanBlobs(0); err != nil || result.Removed != 0 {
		t.Fatalf("in-flight PruneOrphanBlobs = %+v, %v, want nothing removed", result, err)
	}
	if has, err := svc.blobStored(id); err != nil || !has {
		t.Fatalf("in-flight blob = %v, %v, want kept", has, err)
	}
	svc.finishBlobWrite(id)
	if result, err := svc.PruneOrphanBlobs(0); err != nil || result.Removed != 1 {
		t.Fatalf("finished PruneOrphanBlobs = %+v, %v, want one removed", result, err)
	}
}

// TestPruneOrphanBlobsToleratesMissingFile covers a blob that disappeared
// outside the store (or lost a delete race): the sweep reports no error.
func TestPruneOrphanBlobsToleratesMissingFile(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	id, err := svc.putBlob([]byte("already gone"))
	if err != nil {
		t.Fatalf("putBlob: %v", err)
	}
	if err := os.Remove(blobFilePath(svc, id)); err != nil {
		t.Fatalf("remove blob file: %v", err)
	}
	result, err := svc.PruneOrphanBlobs(0)
	if err != nil {
		t.Fatalf("PruneOrphanBlobs with a missing file: %v", err)
	}
	if result.Removed != 0 {
		t.Fatalf("prune removed %d, want 0", result.Removed)
	}
}

// TestPruneOrphanBlobsRefusesAnUnknownReferenceSet covers a live document
// that cannot be read: without its references the sweep must not delete
// anything, or a corrupt chat could lose its pictures to a later repair.
func TestPruneOrphanBlobsRefusesAnUnknownReferenceSet(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	id, err := svc.putBlob([]byte("an orphan beside an unreadable chat"))
	if err != nil {
		t.Fatalf("putBlob: %v", err)
	}
	corrupt := filepath.Join(svc.dir, "chat-bbbbbbbb.snapshot.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0600); err != nil {
		t.Fatalf("write corrupt snapshot: %v", err)
	}
	if _, err := svc.PruneOrphanBlobs(0); err == nil {
		t.Fatal("PruneOrphanBlobs accepted an unreadable live chat")
	}
	if has, err := svc.blobStored(id); err != nil || !has {
		t.Fatalf("blob after refused prune = %v, %v, want kept", has, err)
	}
}
