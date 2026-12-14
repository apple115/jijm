package hostcore

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"jijm/internal/core"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

// newPresentationRuntime is a host loop that never starts an engine: the
// presentation RPC only reads a chat row and writes it back.
func newPresentationRuntime(t *testing.T, svc *localstore.Service) (*ChatRuntime, *sessionLoop) {
	t.Helper()
	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	var pushes int
	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
		Changed:  func() { pushes++ },
	})
	t.Cleanup(func() { _ = pushes })
	return r, loop
}

func archivedAtOf(t *testing.T, svc *localstore.Service, chatID string) int64 {
	t.Helper()
	meta, ok := svc.ChatMeta(chatID)
	if !ok {
		t.Fatalf("chat %s is gone from the document", chatID)
	}
	return meta.ArchivedAt
}

func TestUpdateChatPresentationArchivesAndRestores(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-present")
	r, loop := newPresentationRuntime(t, svc)

	loop.do(t, func() {
		r.setChatUnread(meta.ID, true)
		if err := r.UpdateChatPresentation(meta.ID, remote.ChatPresentation{Archived: ptr(true)}); err != nil {
			t.Fatalf("archive: %v", err)
		}
	})
	if stamp := archivedAtOf(t, svc, meta.ID); stamp == 0 {
		t.Fatal("archiving wrote no stamp into the document")
	}
	// An archived chat still travels, with its stamp: the phone's archive page
	// is the same list the desktop's is.
	loop.do(t, func() {
		snap := WorkspaceSnapshot(1, nil, nil, r.ListState())
		if len(snap.Chats) != 1 {
			t.Fatalf("snapshot chats = %+v, want the archived chat", snap.Chats)
		}
		chat := snap.Chats[0]
		if chat.ArchivedAt == nil || *chat.ArchivedAt == 0 {
			t.Fatalf("archived_at = %v, want the stamp", chat.ArchivedAt)
		}
		// Hiding a chat hides its unread dot; the row must not keep one.
		if chat.Unread {
			t.Fatal("an archived chat kept its unread bit")
		}
	})

	loop.do(t, func() {
		if err := r.UpdateChatPresentation(meta.ID, remote.ChatPresentation{Archived: ptr(false)}); err != nil {
			t.Fatalf("restore: %v", err)
		}
	})
	if stamp := archivedAtOf(t, svc, meta.ID); stamp != 0 {
		t.Fatalf("restoring left archived_at = %d in the document", stamp)
	}
	loop.do(t, func() {
		snap := WorkspaceSnapshot(2, nil, nil, r.ListState())
		if len(snap.Chats) != 1 || snap.Chats[0].ArchivedAt == nil || *snap.Chats[0].ArchivedAt != 0 {
			t.Fatalf("restored chats = %+v, want a present 0", snap.Chats)
		}
	})
}

func TestUpdateChatPresentationIsIdempotent(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-present-idem")
	r, loop := newPresentationRuntime(t, svc)

	var first int64
	loop.do(t, func() {
		if err := r.UpdateChatPresentation(meta.ID, remote.ChatPresentation{Archived: ptr(true)}); err != nil {
			t.Fatalf("first archive: %v", err)
		}
		first = archivedAtOf(t, svc, meta.ID)
		if err := r.UpdateChatPresentation(meta.ID, remote.ChatPresentation{Archived: ptr(true)}); err != nil {
			t.Fatalf("second archive: %v", err)
		}
	})
	if again := archivedAtOf(t, svc, meta.ID); again != first {
		t.Fatalf("archived_at moved on a repeat: %d then %d", first, again)
	}
}

func TestUpdateChatPresentationRefusesWhatTheDesktopRefuses(t *testing.T) {
	svc := openRuntimeService(t)
	bot := createProjectChat(t, svc, "c-present-bot", "pppppppp", core.ChatRoleBot)
	r, loop := newPresentationRuntime(t, svc)

	loop.do(t, func() {
		err := r.UpdateChatPresentation(bot.ID, remote.ChatPresentation{Archived: ptr(true)})
		if !errors.Is(err, remote.ErrChatRefused) {
			t.Fatalf("archiving a bot chat = %v, want ErrChatRefused", err)
		}
	})
	if stamp := archivedAtOf(t, svc, bot.ID); stamp != 0 {
		t.Fatalf("a refused archive still wrote archived_at = %d", stamp)
	}
}

func TestUpdateChatPresentationRenames(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-present-title")
	r, loop := newPresentationRuntime(t, svc)

	loop.do(t, func() {
		if err := r.UpdateChatPresentation(meta.ID, remote.ChatPresentation{Title: ptr("  发布   检查 ")}); err != nil {
			t.Fatalf("rename: %v", err)
		}
	})
	renamed, _ := svc.ChatMeta(meta.ID)
	if renamed.Title != "发布 检查" {
		t.Fatalf("title = %q, want the collapsed name", renamed.Title)
	}
	if renamed.AutoTitle {
		t.Fatal("a chosen name stayed flagged as an automatic title")
	}

	long := ""
	for i := 0; i < 100; i++ {
		long += "字"
	}
	loop.do(t, func() {
		if err := r.UpdateChatPresentation(meta.ID, remote.ChatPresentation{Title: &long}); err != nil {
			t.Fatalf("long rename: %v", err)
		}
	})
	capped, _ := svc.ChatMeta(meta.ID)
	if got := len([]rune(capped.Title)); got != 64 {
		t.Fatalf("capped title = %d runes, want 64", got)
	}

	loop.do(t, func() {
		err := r.UpdateChatPresentation(meta.ID, remote.ChatPresentation{Title: ptr("   ")})
		if !errors.Is(err, remote.ErrChatTitleInvalid) {
			t.Fatalf("empty rename = %v, want ErrChatTitleInvalid", err)
		}
	})
}

func TestUpdateChatPresentationUnknownChat(t *testing.T) {
	svc := openRuntimeService(t)
	r, loop := newPresentationRuntime(t, svc)

	loop.do(t, func() {
		err := r.UpdateChatPresentation("c-missing", remote.ChatPresentation{Archived: ptr(true)})
		if !errors.Is(err, remote.ErrUnknownChat) {
			t.Fatalf("unknown chat = %v, want ErrUnknownChat", err)
		}
	})
}

// ptr is the one-line pointer for an optional wire field.
func ptr[T any](v T) *T { return &v }
