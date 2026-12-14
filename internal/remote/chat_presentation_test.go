package remote

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

type chatPresentationCall struct {
	chatID string
	want   ChatPresentation
}

type chatPresentationTestBackend struct {
	Backend
	mu    sync.Mutex
	calls []chatPresentationCall
	err   error
}

func (b *chatPresentationTestBackend) UpdateChatPresentation(chatID string, want ChatPresentation) error {
	b.mu.Lock()
	b.calls = append(b.calls, chatPresentationCall{chatID: chatID, want: want})
	err := b.err
	b.mu.Unlock()
	if err != nil {
		return err
	}
	if fb, ok := b.Backend.(*fakeBackend); ok && want.Archived != nil {
		fb.mu.Lock()
		for i := range fb.snapshot.Chats {
			if fb.snapshot.Chats[i].ID != chatID {
				continue
			}
			stamp := int64(0)
			if *want.Archived {
				stamp = 1700000000000
			}
			fb.snapshot.Chats[i].ArchivedAt = &stamp
		}
		fb.mu.Unlock()
	}
	return nil
}

func (b *chatPresentationTestBackend) recorded() []chatPresentationCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]chatPresentationCall(nil), b.calls...)
}

// An archived chat keeps its stamp on the wire, and a host that predates the
// field omits the key instead of claiming "not archived": a client tells the
// two apart to decide whether it owns the state or the host does.
func TestChatSummaryArchivedAtFieldIsPresentOrAbsent(t *testing.T) {
	zero := int64(0)
	raw, err := json.Marshal(ChatSummary{ID: "c1", ArchivedAt: &zero})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if stamp, exists := decoded["archived_at"]; !exists || stamp != float64(0) {
		t.Fatalf("archived_at = %v (present %v), want a present 0: %s", stamp, exists, raw)
	}

	oldHost, err := json.Marshal(ChatSummary{ID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	var oldDecoded map[string]any
	if err := json.Unmarshal(oldHost, &oldDecoded); err != nil {
		t.Fatal(err)
	}
	if _, exists := oldDecoded["archived_at"]; exists {
		t.Fatalf("a host without the field must omit it: %s", oldHost)
	}
}

func TestServerChatPresentationArchivesAndBroadcasts(t *testing.T) {
	fb := newFakeBackend()
	fb.snapshot.Chats = []ChatSummary{{ID: "chat-1", Status: "done"}}
	backend := &chatPresentationTestBackend{Backend: fb}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	srv.Publish()
	client.readEvent(t, "chats", 2*time.Second)
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	resp := client.request(t, "chat.presentation", map[string]any{"chat_id": "chat-1", "archived": true})
	if !resp.OK {
		t.Fatalf("chat.presentation failed: %+v", resp.Error)
	}
	calls := backend.recorded()
	if len(calls) != 1 || calls[0].chatID != "chat-1" {
		t.Fatalf("calls = %+v, want one call for chat-1", calls)
	}
	if calls[0].want.Archived == nil || !*calls[0].want.Archived {
		t.Fatalf("archived = %+v, want true", calls[0].want.Archived)
	}
	if calls[0].want.Title != nil {
		t.Fatalf("title = %+v, want it left alone", *calls[0].want.Title)
	}

	srv.Publish()
	var after chatsEvent
	if err := json.Unmarshal(client.readEvent(t, "chats", 2*time.Second), &after); err != nil {
		t.Fatal(err)
	}
	// The archived chat stays in the frame with its stamp: the phone's archive
	// page is the same list the desktop's is, not a guess from what is missing.
	if len(after.Chats) != 1 || after.Chats[0].ArchivedAt == nil || *after.Chats[0].ArchivedAt == 0 {
		t.Fatalf("published chats = %+v, want the chat with an archive stamp", after.Chats)
	}
}

func TestServerChatPresentationRenames(t *testing.T) {
	backend := &chatPresentationTestBackend{Backend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.presentation", map[string]any{"chat_id": "chat-1", "title": "  发布   检查 "})
	if !resp.OK {
		t.Fatalf("chat.presentation failed: %+v", resp.Error)
	}
	calls := backend.recorded()
	if len(calls) != 1 || calls[0].want.Title == nil || *calls[0].want.Title != "  发布   检查 " {
		t.Fatalf("calls = %+v, want the typed title handed to the backend", calls)
	}
	if calls[0].want.Archived != nil {
		t.Fatalf("archived = %+v, want it left alone", *calls[0].want.Archived)
	}
}

func TestServerChatPresentationReportsHostRefusal(t *testing.T) {
	backend := &chatPresentationTestBackend{
		Backend: newFakeBackend(),
		err:     fmt.Errorf("%w: the chat is running", ErrChatRefused),
	}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.presentation", map[string]any{"chat_id": "chat-1", "archived": true})
	if resp.OK || resp.Error == nil || resp.Error.Code != "chat_refused" {
		t.Fatalf("chat.presentation = %+v, want chat_refused", resp.Error)
	}
}

func TestServerChatPresentationRejectsBadParams(t *testing.T) {
	backend := &chatPresentationTestBackend{Backend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, params := range []any{
		nil,
		map[string]any{},
		map[string]any{"chat_id": ""},
		map[string]any{"chat_id": "chat-1"},
	} {
		resp := client.request(t, "chat.presentation", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("chat.presentation params=%v = %+v, want bad_request", params, resp.Error)
		}
	}
	if calls := backend.recorded(); len(calls) != 0 {
		t.Fatalf("a bad request reached the backend: %+v", calls)
	}
}

func TestServerChatPresentationUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, newFakeBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.presentation", map[string]any{"chat_id": "chat-1", "archived": true})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("chat.presentation = %+v, want unsupported", resp.Error)
	}
}
