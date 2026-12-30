package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

type countingLoadDocService struct {
	localDocsAPI
	mu    sync.Mutex
	calls map[string]int
}

func newCountingLoadDocService(base localDocsAPI) *countingLoadDocService {
	return &countingLoadDocService{
		localDocsAPI: base,
		calls:        make(map[string]int),
	}
}

func (s *countingLoadDocService) LoadChatItems(chatID string) ([]ChatItem, error) {
	s.mu.Lock()
	s.calls[chatID]++
	s.mu.Unlock()
	return s.localDocsAPI.LoadChatItems(chatID)
}

func (s *countingLoadDocService) LoadChatItemsPage(chatID string, beforeIndex, limit int) (core.ChatItemsPage, error) {
	s.mu.Lock()
	s.calls[chatID]++
	s.mu.Unlock()
	return s.localDocsAPI.LoadChatItemsPage(chatID, beforeIndex, limit)
}

func (s *countingLoadDocService) callCount(chatID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[chatID]
}

func (s *countingLoadDocService) totalCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, n := range s.calls {
		total += n
	}
	return total
}

func seedTestChatsWithItems(t *testing.T, svc *localDocsService, count int) []Chat {
	t.Helper()
	chats := make([]Chat, 0, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("1000000%x", i)
		meta := Chat{
			ID:      id,
			Title:   fmt.Sprintf("chat %d", i),
			Created: int64(1762764000 + i),
			Updated: int64(1762764000000 + i*1000),
		}
		chats = append(chats, meta)
	}
	writeLocalChats(t, svc, chats)
	for i, meta := range chats {
		if _, err := svc.AppendChatItem(meta.ID, ChatItem{
			Kind: ChatUser,
			Text: fmt.Sprintf("hello %d", i),
			Time: time.UnixMilli(meta.Updated),
		}); err != nil {
			t.Fatalf("AppendChatItem(%s): %v", meta.ID, err)
		}
	}
	return chats
}

func drainMemoryPosts(t *testing.T, posted <-chan func(), want int) {
	t.Helper()
	for i := 0; i < want; i++ {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for posted callback %d/%d", i+1, want)
		}
	}
}

func drainAllMemoryPosts(posted <-chan func(), quiet time.Duration) {
	timer := time.NewTimer(quiet)
	defer timer.Stop()
	for {
		select {
		case fn := <-posted:
			fn()
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(quiet)
		case <-timer.C:
			return
		}
	}
}

func TestApplyLoadedChatsOnlyReplaysActiveChat(t *testing.T) {
	settingsFile(t)
	svc := mustOpenLocalDocs(t, t.TempDir())
	chats := seedTestChatsWithItems(t, svc, 8)
	counting := newCountingLoadDocService(svc)

	a := New("")
	a.localDocs = counting
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }
	a.restoreChatID = chats[7].ID

	a.applyLoadedChats(chats)
	drainMemoryPosts(t, posted, 1)
	drainAllMemoryPosts(posted, 100*time.Millisecond)

	if got := counting.totalCalls(); got != 1 {
		t.Fatalf("LoadChatItems total calls = %d, want 1", got)
	}
	if got := counting.callCount(chats[7].ID); got != 1 {
		t.Fatalf("active chat %s calls = %d, want 1", chats[7].ID, got)
	}
	for i := 0; i < 7; i++ {
		c := a.chatByID(chats[i].ID)
		if c == nil {
			t.Fatalf("missing chat %s", chats[i].ID)
		}
		if len(c.items) != 0 {
			t.Fatalf("inactive chat %s retained %d items, want 0", chats[i].ID, len(c.items))
		}
	}
	if got := len(a.chatByID(chats[7].ID).items); got != 1 {
		t.Fatalf("active chat %s items = %d, want 1", chats[7].ID, got)
	}
}

func TestSelectChatEvictsOldestInactiveItemsAndReloads(t *testing.T) {
	settingsFile(t)
	svc := mustOpenLocalDocs(t, t.TempDir())
	chats := seedTestChatsWithItems(t, svc, 8)
	counting := newCountingLoadDocService(svc)

	a := New("")
	a.localDocs = counting
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }
	a.chatsLoaded = true
	a.projectsLoaded = true
	link := &remoteChatLink{cancel: func() {}}

	a.chats = nil
	a.activeChatID = ""
	for _, meta := range chats {
		c := &chatState{meta: meta}
		c.list.initChatFollowViewState()
		a.chats = append(a.chats, c)
		link.noteChatRows(meta.ID, true)
	}

	// Register the link before any selection: evictions during the loop must
	// unmark its loaded rows, which they cannot do for a link added later.
	// The host record keeps syncRemoteChatLink from dropping the link (it
	// prunes links whose host is absent from the registry).
	a.remoteHosts = settingsHostManagerForTest(t, remoteHostRecord{
		HostID:          "0123456789abcdef",
		Name:            "Host 1",
		Kind:            "macos",
		Addrs:           []string{"127.0.0.1:47800"},
		CertFingerprint: strings.Repeat("ab", 32),
		PSK:             base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, remote.PSKSize)),
		WorkspaceID:     "ws-evict",
		DeviceID:        "dev-evict",
	})
	a.remoteChats = map[string]*remoteChatLink{"0123456789abcdef": link}
	for i := 0; i < 7; i++ {
		a.selectChat(a.chats[i].meta.ID)
		// Settle fully after each switch so this chat's load completes while
		// it is active; draining only one callback lets the mirror stash
		// clear a never-loaded chat's items without going through eviction
		// (and its remote-link unmarking) at all.
		drainAllMemoryPosts(posted, 100*time.Millisecond)
	}
	a.selectChat(a.chats[7].meta.ID)
	drainAllMemoryPosts(posted, 100*time.Millisecond)

	resident := 0
	for i := 0; i < 8; i++ {
		if len(a.chats[i].items) > 0 {
			resident++
		}
	}
	if resident > maxResidentChats {
		t.Fatalf("resident chats = %d, want <= %d", resident, maxResidentChats)
	}
	for i := 0; i < 8-maxResidentChats; i++ {
		id := chats[i].ID
		if len(a.chats[i].items) != 0 {
			t.Fatalf("oldest inactive chat %s still has %d items", id, len(a.chats[i].items))
		}
		if i == 8-maxResidentChats-1 && link.chatRowsLoaded(id) {
			t.Fatalf("evicted chat %s still marked loaded on remoteChatLink", id)
		}
	}
	for i := 8 - maxResidentChats; i < 8; i++ {
		id := chats[i].ID
		if len(a.chats[i].items) != 1 {
			t.Fatalf("recent chat %s has %d items, want 1", id, len(a.chats[i].items))
		}
	}

	before := counting.callCount(chats[0].ID)
	a.selectChat(a.chats[0].meta.ID)
	drainAllMemoryPosts(posted, 100*time.Millisecond)
	if got := counting.callCount(chats[0].ID); got != before+1 {
		t.Fatalf("reselecting evicted chat %s calls = %d, want %d", chats[0].ID, got, before+1)
	}
	if got := len(a.chats[0].items); got != 1 {
		t.Fatalf("reloaded chat %s items = %d, want 1", chats[0].ID, got)
	}
}

func TestRefreshChatDocProjectionSkipsColdInactiveChat(t *testing.T) {
	settingsFile(t)
	svc := mustOpenLocalDocs(t, t.TempDir())
	chats := seedTestChatsWithItems(t, svc, 2)
	counting := newCountingLoadDocService(svc)

	a := New("")
	a.localDocs = counting
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.chatsLoaded = true
	a.projectsLoaded = true
	a.chats = nil
	for _, meta := range chats {
		c := &chatState{meta: meta}
		c.list.initChatFollowViewState()
		a.chats = append(a.chats, c)
	}
	a.activeChatID = chats[0].ID

	a.refreshChatDocProjection(chats[1].ID)
	drainAllMemoryPosts(posted, 100*time.Millisecond)

	if got := counting.callCount(chats[1].ID); got != 0 {
		t.Fatalf("cold inactive chat %s triggered %d LoadChatItems calls, want 0", chats[1].ID, got)
	}
}
