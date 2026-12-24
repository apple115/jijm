package hostcore

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/localstore"
)

// TestChatRuntimeResendAfterRestartDoesNotRunTwice is the (B) regression
// test: a phone item that already executed to done must not run again when
// the client resends the same itemID after the host restarted (here:
// runtime stopped, document service closed and reopened on the same
// directory, brand-new ChatRuntime with empty in-memory executor state).
// The dedup it relies on is the persisted item.exec state in the chat
// document, checked by ChatRuntime.Send via Docs.ChatItemExec.
func TestChatRuntimeResendAfterRestartDoesNotRunTwice(t *testing.T) {
	dir := t.TempDir()
	svc, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	meta := createRuntimeChat(t, svc, "bbbb0001")
	itemID, err := svc.AppendChatItem(meta.ID, core.ChatItem{Kind: core.ChatUser, Text: "restart resend me"})
	if err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}

	var mu sync.Mutex
	var fakes []*fakeRuntimeChat
	oldStart := startRuntimeSession
	startRuntimeSession = func(_ context.Context, start runtimeStart) (chatSession, error) {
		fake := newFakeRuntimeChatForEngine(start.id, "sess-restart-resend")
		mu.Lock()
		fakes = append(fakes, fake)
		mu.Unlock()
		return fake, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	turnCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		total := 0
		for _, fake := range fakes {
			total += len(fake.textsSnapshot())
		}
		return total
	}

	settings := filepath.Join(t.TempDir(), "settings.json")

	loop1 := newSessionLoop()
	defer loop1.stop()
	r1 := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop1.post,
		Cwd:      t.TempDir(),
		Settings: settings,
		Notice:   func(string, bool) {},
	})
	loop1.do(t, r1.Start)
	loop1.do(t, func() {
		if err := r1.Send(meta.ID, "restart resend me", itemID, nil, nil); err != nil {
			t.Fatalf("first Send: %v", err)
		}
	})
	waitRuntime(t, loop1, "first turn done", func() bool {
		state, exists, err := svc.ChatItemExec(meta.ID, itemID)
		return err == nil && exists && state == "done"
	})
	if got := turnCount(); got != 1 {
		t.Fatalf("turn starts after first send = %d, want 1", got)
	}

	// Stop the runtime and close the document service, then reopen the
	// same directory: every in-memory dedup table (executor Highest/Last,
	// pending queues, remote seen maps) is gone, only the document's
	// persisted item.exec state survives.
	loop1.do(t, r1.Stop)
	loop1.stop()
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	svc2, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatalf("reopen OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc2.Close() })

	loop2 := newSessionLoop()
	defer loop2.stop()
	r2 := NewChatRuntime(SessionConfig{
		Docs:     svc2,
		Context:  context.Background(),
		Post:     loop2.post,
		Cwd:      t.TempDir(),
		Settings: settings,
		Notice:   func(string, bool) {},
	})
	loop2.do(t, r2.Start)
	defer loop2.do(t, r2.Stop)

	loop2.do(t, func() {
		if err := r2.Send(meta.ID, "restart resend me", itemID, nil, nil); err != nil {
			t.Fatalf("resend after restart: %v", err)
		}
		c := r2.chat(meta.ID)
		if c == nil {
			t.Fatal("chat session missing after restart")
		}
		if c.starting || c.sending || c.working || c.turn != nil || len(c.pending) != 0 {
			t.Fatalf("resend queued a duplicate turn: starting=%v sending=%v working=%v pending=%d turn=%v",
				c.starting, c.sending, c.working, len(c.pending), c.turn != nil)
		}
	})

	waitRuntime(t, loop2, "exec state stays done", func() bool {
		state, exists, err := svc2.ChatItemExec(meta.ID, itemID)
		return err == nil && exists && state == "done"
	})
	// A duplicate turn, if one had been started asynchronously, lands
	// within milliseconds against the fake engine; give it its chance so
	// the count below is a real negative assertion.
	time.Sleep(100 * time.Millisecond)
	if got := turnCount(); got != 1 {
		t.Fatalf("turn starts after restart resend = %d, want 1", got)
	}

	items, err := svc2.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	userRows := 0
	for _, item := range items {
		if item.Kind == core.ChatUser && (item.DocID == itemID || item.ID == itemID) {
			userRows++
		}
	}
	if userRows != 1 {
		t.Fatalf("user rows for item %s = %d, want exactly 1 (items=%+v)", itemID, userRows, items)
	}
}
