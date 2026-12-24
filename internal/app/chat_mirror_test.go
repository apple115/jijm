package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/model"
	"jijm/internal/remote"
)

type fakeMirrorClient struct {
	mu           sync.Mutex
	items        []remote.ChatItem
	calls        int
	offsets      []int
	err          error
	failAtOffset int
	pageErr      error
	done         chan struct{}
}

func newFakeMirrorClient(items []remote.ChatItem) *fakeMirrorClient {
	return &fakeMirrorClient{items: items, failAtOffset: -1, done: make(chan struct{})}
}

func (f *fakeMirrorClient) Call(_ context.Context, method string, params, result any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if method != "chat.mirror" {
		return fmt.Errorf("unexpected method %q", method)
	}
	m, ok := params.(map[string]any)
	if !ok {
		return fmt.Errorf("params = %T, want map[string]any", params)
	}
	offset, _ := m["offset"].(int)
	limit, _ := m["limit"].(int)
	if limit == 0 {
		limit = chatMirrorPageSize
	}
	f.calls++
	f.offsets = append(f.offsets, offset)
	if f.err != nil {
		return f.err
	}
	if f.failAtOffset >= 0 && offset == f.failAtOffset {
		return f.pageErr
	}
	page, ok := result.(*chatMirrorPage)
	if !ok {
		return fmt.Errorf("result = %T, want *chatMirrorPage", result)
	}
	var slice []remote.ChatItem
	if offset > len(f.items) {
		slice = []remote.ChatItem{}
	} else {
		end := offset + limit
		if end > len(f.items) {
			end = len(f.items)
		}
		slice = append([]remote.ChatItem(nil), f.items[offset:end]...)
	}
	if slice == nil {
		slice = []remote.ChatItem{}
	}
	*page = chatMirrorPage{Items: slice, Total: len(f.items), Offset: offset}
	return nil
}

func (f *fakeMirrorClient) Close() error { return nil }

func (f *fakeMirrorClient) Done() <-chan struct{} { return f.done }

func (f *fakeMirrorClient) Events() <-chan model.RemoteEvent { return nil }

func (f *fakeMirrorClient) Hello() (model.ServerHello, bool) {
	return model.ServerHello{}, false
}

func (f *fakeMirrorClient) Err() error { return nil }

func (f *fakeMirrorClient) callCount() (int, []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]int(nil), f.offsets...)
}

type chatMirrorFixture struct {
	app          *App
	loop         *testUILoop
	store        *projectionStore
	chat         *chatState
	chatID       string
	localHostID  string
	remoteHostID string
	fake         *fakeMirrorClient
}

func newChatMirrorFixture(t *testing.T, fake *fakeMirrorClient, boundState remoteChatState) *chatMirrorFixture {
	t.Helper()
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	a := New("")
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	f := &chatMirrorFixture{
		app: a, loop: loop, store: store, fake: fake,
		chatID: "abcdef21", localHostID: "1111111111111111", remoteHostID: "2222222222222222",
	}
	loop.do(t, func() {
		a.localDocs = store
		a.projection = store
		a.localHostEndpoint = &localHostEndpoint{HostID: f.localHostID, WorkspaceID: "mirror-ws"}
		c := newChatState("remote mirror", "")
		c.meta.ID = f.chatID
		c.meta.HostID = f.remoteHostID
		f.chat = c
		a.chats = []*chatState{c}
		a.activeChatID = f.chatID
		a.chat = c.items
		localLink := &remoteChatLink{app: a, state: remoteChatOnline}
		localLink.storeClient(fake)
		boundLink := &remoteChatLink{app: a, state: boundState}
		a.remoteChats = map[string]*remoteChatLink{
			f.localHostID:  localLink,
			f.remoteHostID: boundLink,
		}
	})
	return f
}

func (f *chatMirrorFixture) open(t *testing.T) {
	t.Helper()
	f.loop.do(t, func() { f.app.replayChatHistory(f.chat) })
}

func (f *chatMirrorFixture) items(t *testing.T) []ChatItem {
	t.Helper()
	var out []ChatItem
	f.loop.do(t, func() { out = append([]ChatItem(nil), f.chat.items...) })
	return out
}

func (f *chatMirrorFixture) flags(t *testing.T) (bool, bool) {
	t.Helper()
	var fetching, missing bool
	f.loop.do(t, func() {
		fetching = f.chat.mirrorFetching
		missing = f.chat.mirrorMissing
	})
	return fetching, missing
}

func mirrorTestItems(n int) []remote.ChatItem {
	items := make([]remote.ChatItem, 0, n)
	for i := 1; i != n+1; i++ {
		kind := "assistant"
		if i%2 == 1 {
			kind = "user"
		}
		items = append(items, remote.ChatItem{
			ID:   fmt.Sprintf("%016x", i),
			Kind: kind,
			Text: fmt.Sprintf("msg %d", i),
		})
	}
	return items
}

func TestChatMirrorHistoryFromLocalHost(t *testing.T) {
	fake := newFakeMirrorClient(mirrorTestItems(55))
	f := newChatMirrorFixture(t, fake, remoteChatOffline)

	f.open(t)
	waitFor(t, "mirror history to install", 5*time.Second, func() bool {
		return len(f.items(t)) == 55
	})

	items := f.items(t)
	if len(items) != 55 {
		t.Fatalf("items = %d rows, want 55", len(items))
	}
	if items[0].Text != "msg 1" || items[54].Text != "msg 55" {
		t.Fatalf("first/last = %q/%q, want msg 1/msg 55 (%+v)", items[0].Text, items[54].Text, items[:2])
	}
	rows, err := f.store.LoadChatItems(f.chatID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 55 {
		t.Fatalf("projection rows = %d, want 55 read back", len(rows))
	}
	if got := f.store.ChatVersion(f.chatID); got != 0 {
		t.Fatalf("ChatVersion = %d, want 0 (mirror must not write the projection version)", got)
	}
	calls, offsets := fake.callCount()
	if calls != 2 {
		t.Fatalf("chat.mirror calls = %d offsets=%v, want 2 pages at 0 and 50", calls, offsets)
	}
	if fetching, missing := f.flags(t); fetching || missing {
		t.Fatalf("fetching=%v missing=%v, want false/false", fetching, missing)
	}
}

func TestChatMirrorUnknownChatShowsMissingNotice(t *testing.T) {
	fake := newFakeMirrorClient(nil)
	fake.err = &remote.ProtocolError{Code: "unknown_chat", Message: "unknown_chat"}
	f := newChatMirrorFixture(t, fake, remoteChatOffline)

	f.open(t)
	waitFor(t, "missing notice", 5*time.Second, func() bool {
		for _, it := range f.items(t) {
			if it.Kind == ChatNotice && strings.Contains(it.Text, "尚未同步到本机") {
				return true
			}
		}
		return false
	})

	count := 0
	for _, it := range f.items(t) {
		if it.Kind == ChatNotice && strings.Contains(it.Text, "尚未同步到本机") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("missing notices = %d, want exactly 1", count)
	}
	if fetching, missing := f.flags(t); fetching || !missing {
		t.Fatalf("fetching=%v missing=%v, want false/true", fetching, missing)
	}
	rows, err := f.store.LoadChatItems(f.chatID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("projection rows = %d, want 0 (notice is memory only)", len(rows))
	}
	if got := f.store.ChatVersion(f.chatID); got != 0 {
		t.Fatalf("ChatVersion = %d, want 0", got)
	}
	if calls, _ := fake.callCount(); calls != 1 {
		t.Fatalf("chat.mirror calls = %d, want 1", calls)
	}
}

func TestChatMirrorSkippedWhenBoundHostOnline(t *testing.T) {
	fake := newFakeMirrorClient(mirrorTestItems(55))
	f := newChatMirrorFixture(t, fake, remoteChatOnline)

	f.open(t)
	time.Sleep(150 * time.Millisecond)
	if calls, offsets := fake.callCount(); calls != 0 {
		t.Fatalf("chat.mirror calls = %d offsets=%v, want 0 while bound host is online", calls, offsets)
	}
}

func TestChatMirrorFetchAbandonsPartialHistory(t *testing.T) {
	fake := newFakeMirrorClient(mirrorTestItems(55))
	fake.failAtOffset = chatMirrorPageSize
	fake.pageErr = errors.New("boom")

	items, _, missing, err := fetchChatMirrorHistory(fake, "abcdef21")
	if err == nil {
		t.Fatal("fetch error = nil, want the second page error")
	}
	if missing {
		t.Fatal("missing = true, want false for a generic page error")
	}
	if items != nil {
		t.Fatalf("items = %d rows, want nil (half history discarded)", len(items))
	}
}
