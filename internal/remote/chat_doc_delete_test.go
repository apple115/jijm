package remote

import (
	"sync"
	"testing"
)

type chatDocDeleteTestBackend struct {
	Backend
	mu    sync.Mutex
	calls []string
	err   error
}

func (b *chatDocDeleteTestBackend) DeleteChatDoc(chatID string) error {
	b.mu.Lock()
	b.calls = append(b.calls, chatID)
	err := b.err
	b.mu.Unlock()
	return err
}

func (b *chatDocDeleteTestBackend) recorded() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.calls...)
}

func TestServerChatDocDeleteSuccess(t *testing.T) {
	backend := &chatDocDeleteTestBackend{Backend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.doc_delete", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.doc_delete failed: %+v", resp.Error)
	}
	if got := string(resp.Result); got != "{}" {
		t.Fatalf("chat.doc_delete result = %s, want {}", got)
	}
	if calls := backend.recorded(); len(calls) != 1 || calls[0] != "chat-1" {
		t.Fatalf("calls = %+v, want one call for chat-1", calls)
	}
}

func TestServerChatDocDeleteRejectsBadParams(t *testing.T) {
	backend := &chatDocDeleteTestBackend{Backend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, params := range []any{
		nil,
		map[string]any{},
		map[string]any{"chat_id": ""},
	} {
		resp := client.request(t, "chat.doc_delete", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("chat.doc_delete params=%v = %+v, want bad_request", params, resp.Error)
		}
	}
	if calls := backend.recorded(); len(calls) != 0 {
		t.Fatalf("a bad request reached the backend: %+v", calls)
	}
}

func TestServerChatDocDeleteUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, newFakeBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.doc_delete", map[string]any{"chat_id": "chat-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("chat.doc_delete = %+v, want unsupported", resp.Error)
	}

	// Parameter validation still wins over the capability check.
	resp = client.request(t, "chat.doc_delete", map[string]any{})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("bad-params resp = %+v, want bad_request", resp.Error)
	}
}
