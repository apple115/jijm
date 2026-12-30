package localstore

import (
	"context"
	"testing"

	"jijm/internal/core"
)

// EvictIdleDocs must release every loaded doc, and the next page load must
// transparently reload it from disk with items intact.
func TestEvictIdleDocsReleasesAndReloads(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer svc.Close()

	for _, id := range []string{"idle-a", "idle-b"} {
		if err := svc.CreateChatRow(core.Chat{ID: id, Title: id, Created: 1000, Updated: 1000}); err != nil {
			t.Fatalf("CreateChatRow(%s): %v", id, err)
		}
		if _, err := svc.AppendChatItem(id, core.ChatItem{Kind: core.ChatUser, Text: "hello " + id}); err != nil {
			t.Fatalf("AppendChatItem(%s): %v", id, err)
		}
		if _, err := svc.LoadChatItemsPage(id, -1, 10); err != nil {
			t.Fatalf("LoadChatItemsPage(%s): %v", id, err)
		}
	}

	svc.mu.Lock()
	loaded := len(svc.chats)
	svc.mu.Unlock()
	if loaded == 0 {
		t.Fatal("expected at least one loaded chat doc before eviction")
	}

	// Pending writes are never evicted; after 20 idle minutes they have long
	// flushed, which Flush stands in for here.
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	svc.EvictIdleDocs()

	svc.mu.Lock()
	remaining := len(svc.chats)
	svc.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("loaded docs after EvictIdleDocs = %d, want 0", remaining)
	}

	page, err := svc.LoadChatItemsPage("idle-a", -1, 10)
	if err != nil {
		t.Fatalf("reload after eviction: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Text != "hello idle-a" {
		t.Fatalf("reloaded items = %+v, want the original single item", page.Items)
	}
}
