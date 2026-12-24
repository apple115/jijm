package remote

import (
	"encoding/json"
	"strings"
	"testing"

	"jijm/internal/localsync"
)

func bigSyncMessage(t *testing.T, size int, tag string) localsync.Message {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"doc": "chat-" + tag,
		"pad": strings.Repeat("x", size),
	})
	if err != nil {
		t.Fatalf("marshal %s message: %v", tag, err)
	}
	return localsync.Message{Type: localsync.TypeOps, Payload: raw}
}

func smallSyncRequest(t *testing.T) localsync.Message {
	t.Helper()
	msg, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: "chat-1"})
	if err != nil {
		t.Fatalf("build pull: %v", err)
	}
	return msg
}

type syncPage struct {
	Messages []localsync.Message `json:"messages"`
	More     bool                `json:"more"`
}

func decodeSyncPage(t *testing.T, msg serverMessage) syncPage {
	t.Helper()
	if !msg.OK {
		t.Fatalf("sync failed: %+v", msg.Error)
	}
	var page syncPage
	if err := json.Unmarshal(msg.Result, &page); err != nil {
		t.Fatalf("decode sync page %s: %v", msg.Result, err)
	}
	return page
}

func emptySyncBatch() map[string]any {
	return map[string]any{"messages": []localsync.Message{}}
}

func TestServerSyncPagesLargeReplies(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	first := bigSyncMessage(t, 600<<10, "first")
	second := bigSyncMessage(t, 600<<10, "second")
	backend.setSyncOut([]localsync.Message{first, second})

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	page := decodeSyncPage(t, callSync(t, client, map[string]any{
		"messages": []localsync.Message{smallSyncRequest(t)},
	}))
	if len(page.Messages) != 1 || !page.More {
		t.Fatalf("first page = %d messages more=%v, want one message and more", len(page.Messages), page.More)
	}
	if len(page.Messages[0].Payload) != len(first.Payload) {
		t.Fatalf("first page payload = %d bytes, want %d", len(page.Messages[0].Payload), len(first.Payload))
	}

	page = decodeSyncPage(t, callSync(t, client, emptySyncBatch()))
	if len(page.Messages) != 1 || page.More {
		t.Fatalf("second page = %d messages more=%v, want one message and no more", len(page.Messages), page.More)
	}
	if len(page.Messages[0].Payload) != len(second.Payload) {
		t.Fatalf("second page payload = %d bytes, want %d", len(page.Messages[0].Payload), len(second.Payload))
	}

	page = decodeSyncPage(t, callSync(t, client, emptySyncBatch()))
	if len(page.Messages) != 0 || page.More {
		t.Fatalf("idle empty batch = %d messages more=%v, want empty", len(page.Messages), page.More)
	}
	if got := backend.syncCallCount(); got != 1 {
		t.Fatalf("backend sync calls = %d, want 1", got)
	}
}

func TestServerSyncQueuedReplyCap(t *testing.T) {
	previous := syncReplyQueueBytes
	syncReplyQueueBytes = 512 << 10
	t.Cleanup(func() { syncReplyQueueBytes = previous })

	srv, backend, device, certPEM := newTestServer(t)

	backend.setSyncOut([]localsync.Message{
		bigSyncMessage(t, 600<<10, "one"),
		bigSyncMessage(t, 600<<10, "two"),
	})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := callSync(t, client, map[string]any{
		"messages": []localsync.Message{smallSyncRequest(t)},
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "sync_backlog" {
		t.Fatalf("oversize queued tail = %+v, want sync_backlog", resp.Error)
	}
	if got := backend.syncCallCount(); got != 1 {
		t.Fatalf("backend sync calls = %d, want 1", got)
	}

	page := decodeSyncPage(t, callSync(t, client, emptySyncBatch()))
	if len(page.Messages) != 0 || page.More {
		t.Fatalf("after refusal = %d messages more=%v, want empty", len(page.Messages), page.More)
	}
}
