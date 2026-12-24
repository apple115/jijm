package remote

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

type mirrorCall struct {
	chatID string
	offset int
	limit  int
}

// mirrorFakeBackend serves chat.mirror from a fixed item list on top of the
// shared fakeBackend, which deliberately has no FullChatItems of its own so
// the unsupported path stays testable with the plain fixture.
type mirrorFakeBackend struct {
	*fakeBackend
	mu    sync.Mutex
	items []ChatItem
	err   error
	calls []mirrorCall
}

func (b *mirrorFakeBackend) FullChatItems(chatID string, offset, limit int) ([]ChatItem, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, mirrorCall{chatID: chatID, offset: offset, limit: limit})
	if b.err != nil {
		return nil, 0, b.err
	}
	if chatID != "chat-1" {
		return nil, 0, ErrUnknownChat
	}
	total := len(b.items)
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset >= total {
		return []ChatItem{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return append([]ChatItem(nil), b.items[offset:end]...), total, nil
}

func (b *mirrorFakeBackend) mirrorCalls() []mirrorCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]mirrorCall(nil), b.calls...)
}

func mirrorItems(count int) []ChatItem {
	items := make([]ChatItem, 0, count)
	for i := 0; i < count; i++ {
		items = append(items, ChatItem{
			ID:   fmt.Sprintf("item-%03d", i),
			Kind: "user",
			Text: fmt.Sprintf("item-%03d", i),
		})
	}
	return items
}

type mirrorResult struct {
	Items  []ChatItem `json:"items"`
	Total  int        `json:"total"`
	Offset int        `json:"offset"`
}

// newMirrorServer starts a host whose post (the UI-thread hop callUI uses)
// discards its work: chat.mirror must still answer, because it runs on the
// connection goroutine and never calls callUI. A dispatch that posted to
// the UI thread would stall into not_ready here instead.
func newMirrorServer(t *testing.T, backend Backend) (*Server, Device, []byte) {
	t.Helper()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(func()) {})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv, device, certPEM
}

func mirrorRequest(t *testing.T, client *testClient, params map[string]any) mirrorResult {
	t.Helper()
	resp := client.request(t, "chat.mirror", params)
	if !resp.OK {
		t.Fatalf("chat.mirror %v failed: %+v", params, resp.Error)
	}
	var result mirrorResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("decode chat.mirror result %q: %v", resp.Result, err)
	}
	if result.Items == nil {
		t.Fatalf("chat.mirror %v returned null items: %s", params, resp.Result)
	}
	return result
}

func TestChatMirrorRPC(t *testing.T) {
	backend := &mirrorFakeBackend{fakeBackend: newFakeBackend(), items: mirrorItems(250)}
	srv, device, certPEM := newMirrorServer(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// Pages stitch back into the full history past the live 200 window.
	var stitched []string
	for offset := 0; offset < 250; offset += 100 {
		result := mirrorRequest(t, client, map[string]any{
			"chat_id": "chat-1", "offset": offset, "limit": 100,
		})
		if result.Total != 250 || result.Offset != offset {
			t.Fatalf("offset=%d total=%d returned offset=%d, want total 250", offset, result.Total, result.Offset)
		}
		for _, item := range result.Items {
			stitched = append(stitched, item.ID)
		}
	}
	if len(stitched) != 250 {
		t.Fatalf("stitched %d items, want 250", len(stitched))
	}
	for i, id := range stitched {
		if want := fmt.Sprintf("item-%03d", i); id != want {
			t.Fatalf("stitched[%d]=%q, want %q", i, id, want)
		}
	}

	// Wire clamping reaches the backend already normalized.
	result := mirrorRequest(t, client, map[string]any{"chat_id": "chat-1", "offset": -3, "limit": 0})
	if result.Offset != 0 || len(result.Items) != 50 || result.Total != 250 {
		t.Fatalf("default limit page = %+v, want offset 0 with 50 of 250", result)
	}
	result = mirrorRequest(t, client, map[string]any{"chat_id": "chat-1", "offset": 0, "limit": 999})
	if len(result.Items) != 200 {
		t.Fatalf("clamped limit page has %d items, want 200", len(result.Items))
	}
	calls := backend.mirrorCalls()
	if last := calls[len(calls)-1]; last.offset != 0 || last.limit != 200 {
		t.Fatalf("backend saw %+v for limit 999, want offset 0 limit 200", last)
	}
	if prev := calls[len(calls)-2]; prev.offset != 0 || prev.limit != 50 {
		t.Fatalf("backend saw %+v for offset -3 limit 0, want offset 0 limit 50", prev)
	}

	// An offset at total answers an empty JSON array, not null, with the
	// correct total.
	resp := client.request(t, "chat.mirror", map[string]any{
		"chat_id": "chat-1", "offset": 250, "limit": 10,
	})
	if !resp.OK {
		t.Fatalf("chat.mirror past total failed: %+v", resp.Error)
	}
	if !strings.Contains(string(resp.Result), `"items":[]`) {
		t.Fatalf("past-total result = %s, want items as an empty array", resp.Result)
	}
	var pastEnd mirrorResult
	if err := json.Unmarshal(resp.Result, &pastEnd); err != nil {
		t.Fatalf("decode past-total result: %v", err)
	}
	if pastEnd.Total != 250 || pastEnd.Offset != 250 || len(pastEnd.Items) != 0 {
		t.Fatalf("past-total page = %+v, want total 250 offset 250 empty", pastEnd)
	}

	// Unknown chats map through errorCode to unknown_chat.
	resp = client.request(t, "chat.mirror", map[string]any{"chat_id": "missing", "offset": 0, "limit": 10})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_chat" {
		t.Fatalf("unknown chat resp = %+v, want unknown_chat", resp)
	}

	// A missing chat_id is a bad request, answered before the backend runs.
	before := len(backend.mirrorCalls())
	resp = client.request(t, "chat.mirror", map[string]any{"offset": 0, "limit": 10})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing chat_id resp = %+v, want bad_request", resp)
	}
	if got := len(backend.mirrorCalls()); got != before {
		t.Fatalf("backend calls moved %d -> %d on a bad request", before, got)
	}
}

func TestChatMirrorUnsupported(t *testing.T) {
	// The plain fakeBackend fixture does not implement ChatMirrorBackend.
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.mirror", map[string]any{
		"chat_id": "chat-1", "offset": 0, "limit": 10,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("unsupported resp = %+v, want unsupported", resp)
	}

	// Parameter validation still wins over the capability check.
	resp = client.request(t, "chat.mirror", map[string]any{"offset": 0})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("bad-params resp = %+v, want bad_request", resp)
	}
}
