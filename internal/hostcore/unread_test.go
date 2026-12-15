package hostcore

import (
	"context"
	"path/filepath"
	"testing"

	"jijm/internal/remote"
)

func TestChatRuntimeTurnFinishMarksUnreadPersistsAndClears(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-unread")
	loop := newSessionLoop()
	defer loop.stop()

	settings := filepath.Join(t.TempDir(), "settings.json")
	oldStart := startRuntimeSession
	startRuntimeSession = func(_ context.Context, _ runtimeStart) (chatSession, error) {
		return newFakeRuntimeChat("sess-unread"), nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	newRuntime := func() *ChatRuntime {
		return NewChatRuntime(SessionConfig{
			Docs:     svc,
			Context:  context.Background(),
			Post:     loop.post,
			Cwd:      t.TempDir(),
			Settings: settings,
			Notice:   func(string, bool) {},
		})
	}

	r := newRuntime()
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "hello", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "turn finished and marked unread", func() bool {
		for _, item := range r.ListState() {
			if item.Meta.ID == meta.ID {
				return item.Unread && !item.Working
			}
		}
		return false
	})

	loop.do(t, func() {
		snap := WorkspaceSnapshot(1, nil, nil, r.ListState())
		if len(snap.Chats) != 1 || !snap.Chats[0].Unread {
			t.Fatalf("WorkspaceSnapshot chats = %+v, want Unread=true", snap.Chats)
		}
	})

	// Persisted unread survives host restart.
	r2 := newRuntime()
	loop.do(t, r2.Start)
	defer loop.do(t, r2.Stop)
	loop.do(t, func() {
		snap := WorkspaceSnapshot(1, nil, nil, r2.ListState())
		if len(snap.Chats) != 1 || !snap.Chats[0].Unread {
			t.Fatalf("restarted host chats = %+v, want Unread=true", snap.Chats)
		}
		if err := r2.MarkChatRead(meta.ID); err != nil {
			t.Fatalf("MarkChatRead: %v", err)
		}
		snap = WorkspaceSnapshot(2, nil, nil, r2.ListState())
		if len(snap.Chats) != 1 || snap.Chats[0].Unread {
			t.Fatalf("after MarkChatRead chats = %+v, want Unread=false", snap.Chats)
		}
		if err := r2.MarkChatRead("missing"); err != remote.ErrUnknownChat {
			t.Fatalf("MarkChatRead unknown = %v, want ErrUnknownChat", err)
		}
	})

	r3 := newRuntime()
	loop.do(t, r3.Start)
	defer loop.do(t, r3.Stop)
	loop.do(t, func() {
		snap := WorkspaceSnapshot(1, nil, nil, r3.ListState())
		if len(snap.Chats) != 1 || snap.Chats[0].Unread {
			t.Fatalf("restarted after read chats = %+v, want Unread=false", snap.Chats)
		}
	})
}
