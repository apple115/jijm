package app

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"jijm/internal/remote"
)

func (b *remoteHostTestBackend) UpdateChatPresentation(chatID string, want remote.ChatPresentation) error {
	b.mu.Lock()
	fn := b.onPresentation
	b.mu.Unlock()
	if fn == nil {
		return remote.ErrUnsupported
	}
	return fn(chatID, want)
}

func TestDesktopArchiveAndRenameSyncThroughHostPresentation(t *testing.T) {
	settingsFile(t)
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")

	const chatID = "abcdef21"
	var (
		mu         sync.Mutex
		archivedAt int64
		title      = "Old Title"
	)
	pushSnapshot := func() {
		mu.Lock()
		stamp := archivedAt
		curTitle := title
		mu.Unlock()
		f.backend.setSnapshot(remote.Snapshot{
			Version: uint64(time.Now().UnixNano()),
			Chats: []remote.ChatSummary{{
				ID:         chatID,
				Title:      curTitle,
				ProjectID:  "proj-1",
				HostID:     f.hostID,
				UpdatedMS:  time.Now().UnixMilli(),
				ArchivedAt: &stamp,
			}},
		})
		f.server.Publish()
	}
	f.backend.onPresentation = func(id string, want remote.ChatPresentation) error {
		mu.Lock()
		defer mu.Unlock()
		if id != chatID {
			return remote.ErrUnknownChat
		}
		if want.Archived != nil {
			if *want.Archived {
				archivedAt = 1_763_400_555_000
			} else {
				archivedAt = 0
			}
		}
		if want.Title != nil {
			title = *want.Title
		}
		return nil
	}

	cache, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	if err := cache.CreateChatRow(Chat{ID: chatID, Title: "Old Title", ProjectID: "proj-1", HostID: f.hostID}); err != nil {
		t.Fatal(err)
	}

	f.ui.do(t, func() {
		f.app.docsOverride = nil
		f.app.localDocs = cache
		f.app.projection = cache
		f.app.resetChatDocuments()
		f.app.loadChats()
		f.app.syncRemoteChatLink()
	})
	f.waitOnline()
	waitFor(t, "initial chat loaded", 3*time.Second, func() bool {
		var ok bool
		f.ui.do(t, func() { ok = f.app.chatsLoaded && f.app.chatByID(chatID) != nil })
		return ok
	})
	pushSnapshot()

	// Archive on desktop: RPC reaches host and survives a fresh host chats push.
	f.ui.do(t, func() {
		c := f.app.chatByID(chatID)
		if changed, err := f.app.setChatArchived(c, true, time.Now()); err != nil || !changed {
			t.Fatalf("setChatArchived(true) = (%v, %v)", changed, err)
		}
	})
	waitFor(t, "host received archive", 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return archivedAt > 0
	})
	pushSnapshot()
	waitFor(t, "desktop adopted host archive stamp", 3*time.Second, func() bool {
		var got int64
		f.ui.do(t, func() {
			if c := f.app.chatByID(chatID); c != nil {
				got = c.meta.ArchivedAt
			}
		})
		return got == 1_763_400_555_000
	})

	// Restore on desktop: RPC clears archive on host and survives a fresh push.
	f.ui.do(t, func() {
		c := f.app.chatByID(chatID)
		if changed, err := f.app.setChatArchived(c, false, time.Now()); err != nil || !changed {
			t.Fatalf("setChatArchived(false) = (%v, %v)", changed, err)
		}
	})
	waitFor(t, "host cleared archive", 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return archivedAt == 0
	})
	pushSnapshot()
	waitFor(t, "desktop stays restored after host push", 3*time.Second, func() bool {
		var got int64 = -1
		f.ui.do(t, func() {
			if c := f.app.chatByID(chatID); c != nil {
				got = c.meta.ArchivedAt
			}
		})
		return got == 0
	})

	// Rename on desktop: RPC updates title on host and survives a fresh push.
	f.ui.do(t, func() {
		if ok := f.app.renameChat(chatID, "Renamed Title"); !ok {
			t.Fatal("renameChat returned false")
		}
	})
	waitFor(t, "host received rename", 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return title == "Renamed Title"
	})
	pushSnapshot()
	waitFor(t, "desktop keeps renamed title after host push", 3*time.Second, func() bool {
		var got string
		f.ui.do(t, func() {
			if c := f.app.chatByID(chatID); c != nil {
				got = c.meta.Title
			}
		})
		return got == "Renamed Title"
	})
}

func TestDesktopArchiveRevertsWhenHostRefusesPresentation(t *testing.T) {
	settingsFile(t)
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.onPresentation = func(string, remote.ChatPresentation) error {
		return fmt.Errorf("%w: the chat is running", remote.ErrChatRefused)
	}
	f.ui.do(t, func() {
		c := newChatState("Busy", "proj-1")
		c.meta.ID = "abcdef22"
		c.meta.HostID = f.hostID
		f.app.chats = []*chatState{c}
		f.app.activeChatID = c.meta.ID
		f.app.chatsLoaded = true
		f.app.syncRemoteChatLink()
	})
	f.waitOnline()

	f.ui.do(t, func() {
		c := f.app.chatByID("abcdef22")
		if changed, err := f.app.setChatArchived(c, true, time.Now()); err != nil || !changed {
			t.Fatalf("setChatArchived = (%v, %v)", changed, err)
		}
	})
	waitFor(t, "desktop reverted refused archive", 3*time.Second, func() bool {
		var archivedAt int64
		f.ui.do(t, func() {
			if c := f.app.chatByID("abcdef22"); c != nil {
				archivedAt = c.meta.ArchivedAt
			}
		})
		return archivedAt == 0
	})
}
