package remote

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type chatReadTestBackend struct {
	Backend
	mu    sync.Mutex
	calls []string
}

func (b *chatReadTestBackend) MarkChatRead(chatID string) error {
	b.mu.Lock()
	b.calls = append(b.calls, chatID)
	b.mu.Unlock()
	if fb, ok := b.Backend.(*fakeBackend); ok {
		fb.mu.Lock()
		for i := range fb.snapshot.Chats {
			if fb.snapshot.Chats[i].ID == chatID {
				fb.snapshot.Chats[i].Unread = false
			}
		}
		fb.mu.Unlock()
	}
	return nil
}

func TestChatSummaryCarriesUnread(t *testing.T) {
	raw, err := json.Marshal(ChatSummary{ID: "c1", Unread: true})
	if err != nil {
		t.Fatal(err)
	}
	var got ChatSummary
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Unread {
		t.Fatalf("round-trip Unread = false, raw = %s", raw)
	}
	rawRead, err := json.Marshal(ChatSummary{ID: "c2"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawRead, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, exists := decoded["unread"]; exists {
		t.Fatalf("unread should be omitted when false: %s", rawRead)
	}
}

func TestServerChatMarkReadRoundTripAndBroadcast(t *testing.T) {
	fb := newFakeBackend()
	fb.snapshot.Chats = []ChatSummary{{ID: "chat-1", Status: "done", Unread: true}}
	backend := &chatReadTestBackend{Backend: fb}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	srv.Publish()
	var ev chatsEvent
	if err := json.Unmarshal(client.readEvent(t, "chats", 2*time.Second), &ev); err != nil {
		t.Fatal(err)
	}
	if len(ev.Chats) != 1 || !ev.Chats[0].Unread {
		t.Fatalf("initial chats = %+v, want Unread=true", ev.Chats)
	}
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	resp := client.request(t, "chat.mark_read", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.mark_read failed: %+v", resp.Error)
	}
	backend.mu.Lock()
	calls := append([]string(nil), backend.calls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != "chat-1" {
		t.Fatalf("MarkChatRead calls = %v, want [chat-1]", calls)
	}

	srv.Publish()
	var after chatsEvent
	if err := json.Unmarshal(client.readEvent(t, "chats", 2*time.Second), &after); err != nil {
		t.Fatal(err)
	}
	if len(after.Chats) != 1 || after.Chats[0].Unread {
		t.Fatalf("published chats after mark_read = %+v, want Unread=false", after.Chats)
	}
}

func TestServerChatMarkReadUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, newFakeBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.mark_read", map[string]any{"chat_id": "chat-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("chat.mark_read = %+v, want unsupported", resp.Error)
	}
}

func TestServerChatMarkReadRejectsMissingChatID(t *testing.T) {
	backend := &chatReadTestBackend{Backend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, params := range []any{nil, map[string]any{}, map[string]any{"chat_id": ""}} {
		resp := client.request(t, "chat.mark_read", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("chat.mark_read params=%v = %+v, want bad_request", params, resp.Error)
		}
	}
}
