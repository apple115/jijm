package app

import (
	"sync"
	"testing"
	"time"

	"jijm/internal/blobstore"
)

// blobWantedCall is one blob.wanted the executor emitted.
type blobWantedCall struct {
	deviceID string
	ids      []string
}

// blobWantedRecorder stands in for the live listener. The embedded nil
// interface satisfies every other mobileServerAPI method; the executor only
// calls PushBlobWanted.
type blobWantedRecorder struct {
	mobileServerAPI
	mu    sync.Mutex
	calls []blobWantedCall
}

func (r *blobWantedRecorder) PushBlobWanted(deviceID string, ids []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, blobWantedCall{
		deviceID: deviceID,
		ids:      append([]string(nil), ids...),
	})
}

func (r *blobWantedRecorder) snapshot() []blobWantedCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]blobWantedCall(nil), r.calls...)
}

// chatItemExecForTest reads one item's executor state under the service lock.
func chatItemExecForTest(t *testing.T, svc *localDocsService, chatID, itemID string) (state string, attempt int, errText string) {
	t.Helper()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	chat, err := svc.chatDocLocked(chatID)
	if err != nil {
		t.Fatalf("load chat %s: %v", chatID, err)
	}
	if chat.Items[itemID] == nil {
		t.Fatalf("item %s is not in chat %s", itemID, chatID)
	}
	item := chat.Items[itemID]
	if item.Exec == nil {
		return "", 0, ""
	}
	return item.Exec.State, item.Exec.Attempt, item.Exec.Error
}

// installFakeBlobTimer replaces the no-source deadline with one the test
// fires by hand. It returns the channel that yields the armed callback.
func installFakeBlobTimer(t *testing.T) <-chan func() {
	t.Helper()
	old := chatExecBlobTimer
	t.Cleanup(func() { chatExecBlobTimer = old })
	armed := make(chan func(), 1)
	chatExecBlobTimer = func(d time.Duration, fn func()) {
		select {
		case armed <- fn:
		default:
		}
	}
	return armed
}

func waitBlobTimerArmed(t *testing.T, armed <-chan func()) func() {
	t.Helper()
	select {
	case fn := <-armed:
		return fn
	case <-time.After(2 * time.Second):
		t.Fatal("the missing-blob deadline was never armed")
		return nil
	}
}

// TestWaitingBlobExpiresToBlobMissing covers spec 9's timeout: an item that
// sits in waiting_blob with no source becomes error/blob_missing, so the phone
// can show 失败 and offer 重试.
func TestWaitingBlobExpiresToBlobMissing(t *testing.T) {
	armed := installFakeBlobTimer(t)
	f := newExecFixtures(t)
	const itemID = "6666666666666666"
	f.appendPhoneItem(t, itemID, "where is the picture", []ChatImage{{
		Name: "lost.png", MediaType: "image/png", Data: []byte("never uploaded bytes"),
	}})
	f.pushChatOps(t)

	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "waiting_blob")
	expectNoTurn(t, f.orch)

	f.ui.do(t, waitBlobTimerArmed(t, armed))
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "error")
	state, attempt, errText := chatItemExecForTest(t, f.svc, f.chat.meta.ID, itemID)
	if state != "error" || attempt != 1 || errText != "blob_missing" {
		t.Fatalf("exec = %q attempt=%d error=%q, want error/1/blob_missing", state, attempt, errText)
	}
	expectNoTurn(t, f.orch)
}

// TestBlobMissingRetryWaitsThenRunsWhenBytesArrive covers the recovery path:
// item.retry clears the error and re-queues the item, it waits again for the
// bytes, and blob.put's rescan runs it exactly once.
func TestBlobMissingRetryWaitsThenRunsWhenBytesArrive(t *testing.T) {
	armed := installFakeBlobTimer(t)
	f := newExecFixtures(t)
	const itemID = "7777777777777777"
	picture := []byte("\x89PNG\r\n\x1a\nretried picture")
	f.appendPhoneItem(t, itemID, "retry me", []ChatImage{{
		Name: "late.png", MediaType: "image/png", Data: picture,
	}})
	f.pushChatOps(t)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "waiting_blob")
	f.ui.do(t, waitBlobTimerArmed(t, armed))
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "error")

	f.retryPhoneItem(t, itemID, 2)
	f.pushChatOps(t)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "waiting_blob")
	if state, attempt, errText := chatItemExecForTest(t, f.svc, f.chat.meta.ID, itemID); state != "waiting_blob" || attempt != 2 || errText != "" {
		t.Fatalf("retried exec = %q attempt=%d error=%q, want waiting_blob/2", state, attempt, errText)
	}
	expectNoTurn(t, f.orch)

	id := blobstore.ID(picture)
	f.ui.do(t, func() {
		if err := f.app.BlobPut(id, picture); err != nil {
			t.Fatalf("BlobPut: %v", err)
		}
	})
	expectTurn(t, f.orch, "retry me")
	f.finishTurn(t, false)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "done")
	if _, attempt, _ := chatItemExecForTest(t, f.svc, f.chat.meta.ID, itemID); attempt != 2 {
		t.Fatalf("done attempt = %d, want 2", attempt)
	}
}

// TestBlobWantedAnnouncedOncePerMissingID covers the upload hint: the host
// tells the author's device which ids it lacks, once, with every missing id.
func TestBlobWantedAnnouncedOncePerMissingID(t *testing.T) {
	f := newExecFixtures(t)
	rec := &blobWantedRecorder{}
	f.ui.do(t, func() { f.app.mobileServer = rec })

	const itemID = "8888888888888888"
	first := []byte("first missing picture")
	second := []byte("second missing picture")
	f.appendPhoneItem(t, itemID, "two pictures", []ChatImage{
		{Name: "a.png", MediaType: "image/png", Data: first},
		{Name: "b.png", MediaType: "image/png", Data: second},
	})
	f.pushChatOps(t)
	waitChatExecState(t, f.svc, f.chat.meta.ID, itemID, "waiting_blob")

	waitForBlobWanted(t, rec, 1)
	calls := rec.snapshot()
	if calls[0].deviceID != f.phone.DeviceID() {
		t.Fatalf("blob.wanted device = %q, want author %q", calls[0].deviceID, f.phone.DeviceID())
	}
	want := []string{blobstore.ID(first), blobstore.ID(second)}
	if len(calls[0].ids) != 2 || calls[0].ids[0] != want[0] || calls[0].ids[1] != want[1] {
		t.Fatalf("blob.wanted ids = %v, want %v", calls[0].ids, want)
	}

	// Another rescan of the same waiting item must not repeat the event.
	f.ui.do(t, func() { f.app.onLocalDocumentChanged("chat-" + f.chat.meta.ID) })
	f.ui.do(t, func() {})
	if got := rec.snapshot(); len(got) != 1 {
		t.Fatalf("blob.wanted calls = %d, want 1", len(got))
	}
}

func waitForBlobWanted(t *testing.T, rec *blobWantedRecorder, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if len(rec.snapshot()) >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("blob.wanted calls = %d, want %d", len(rec.snapshot()), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
