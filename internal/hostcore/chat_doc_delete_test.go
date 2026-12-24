package hostcore

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/model"
)

// newDocRuntime is a host loop that never starts an engine: the doc
// channel only reads a chat row and writes it back.
func newDocRuntime(t *testing.T, svc *localstore.Service) (*ChatRuntime, *sessionLoop) {
	t.Helper()
	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice:   func(string, bool) {},
	})
	return r, loop
}

// chatDeleteOpsSince counts chat.delete tombstones for chatID in the
// workspace sync log after vv.
func chatDeleteOpsSince(t *testing.T, svc interface {
	SyncOpsSince(string, doc.VV) ([]doc.Op, bool, error)
}, vv doc.VV, chatID string) int {
	t.Helper()
	ops, complete, err := svc.SyncOpsSince("workspace", vv)
	if err != nil || !complete {
		t.Fatalf("SyncOpsSince(workspace): complete=%v err=%v", complete, err)
	}
	count := 0
	for _, op := range ops {
		if op.Type == "chat.delete" && strings.Contains(string(op.Payload), `"id":"`+chatID+`"`) {
			count++
		}
	}
	return count
}

func TestDeleteChatDocWritesTombstoneAndIsIdempotent(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "d0000001")
	r, loop := newDocRuntime(t, svc)

	vvBefore, err := svc.SyncVV("workspace")
	if err != nil {
		t.Fatalf("SyncVV: %v", err)
	}

	loop.do(t, func() {
		if err := r.DeleteChatDoc(meta.ID); err != nil {
			t.Fatalf("DeleteChatDoc: %v", err)
		}
	})
	if got := chatDeleteOpsSince(t, svc, vvBefore, meta.ID); got != 1 {
		t.Fatalf("chat.delete ops for %s = %d, want 1 in the workspace sync log", meta.ID, got)
	}
	for _, chat := range svc.ChatList() {
		if chat.ID == meta.ID {
			t.Fatalf("ChatList still contains deleted chat %s", meta.ID)
		}
	}

	// Idempotent: deleting again, and deleting an unknown chat, both
	// succeed without writing another tombstone.
	loop.do(t, func() {
		if err := r.DeleteChatDoc(meta.ID); err != nil {
			t.Fatalf("second DeleteChatDoc: %v", err)
		}
		if err := r.DeleteChatDoc("d-missing"); err != nil {
			t.Fatalf("DeleteChatDoc unknown chat: %v", err)
		}
	})
	if got := chatDeleteOpsSince(t, svc, vvBefore, meta.ID); got != 1 {
		t.Fatalf("chat.delete ops after repeats = %d, want still 1", got)
	}
	if got := chatDeleteOpsSince(t, svc, vvBefore, "d-missing"); got != 0 {
		t.Fatalf("chat.delete ops for unknown chat = %d, want 0", got)
	}
}

func TestDeleteChatDocNotReadyWithoutDocs(t *testing.T) {
	r := newMirrorRuntime(t, nil)
	if err := r.DeleteChatDoc("d0000001"); !errors.Is(err, model.ErrNotReady) {
		t.Fatalf("DeleteChatDoc with nil Docs = %v, want ErrNotReady", err)
	}
	var nilRuntime *ChatRuntime
	if err := nilRuntime.DeleteChatDoc("d0000001"); !errors.Is(err, model.ErrNotReady) {
		t.Fatalf("DeleteChatDoc on nil runtime = %v, want ErrNotReady", err)
	}
}
