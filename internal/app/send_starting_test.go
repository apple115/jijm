package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/claude"
)

func noFailureRow(t *testing.T, c *chatState) {
	t.Helper()
	for _, item := range c.items {
		if item.Kind == ChatNotice && item.IsErr {
			t.Fatalf("a failure row appeared: %+v", item)
		}
	}
}

// A send while the sidecar is still starting stays pending and is delivered
// exactly once when the orchestrator becomes ready.
func TestSendWhileSidecarStartingQueuesAndDeliversOnce(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	gate := make(chan struct{})
	orch := &fakeOrch{turns: make(chan string, 4)}
	startSidecar = func(ctx context.Context, opts claude.Options) (engineSession, error) {
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return orch, nil
	}

	a := New("")
	a.runCtx = context.Background()
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	loop.do(t, func() { a.send("hello") })
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "hello" {
		t.Fatalf("items %+v", c.items)
	}
	if len(c.pending) != 1 || c.pending[0].text != "hello" {
		t.Fatalf("pending %+v", c.pending)
	}
	noFailureRow(t, c)

	close(gate)
	select {
	case got := <-orch.turns:
		if got != "hello" {
			t.Fatalf("turn %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the queued turn was never delivered")
	}
	time.Sleep(50 * time.Millisecond)
	if len(c.pending) != 0 || c.items[0].Undelivered {
		t.Fatalf("after delivery pending=%+v undelivered=%v", c.pending, c.items[0].Undelivered)
	}
	select {
	case got := <-orch.turns:
		t.Fatalf("the turn was delivered twice: %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	noFailureRow(t, c)
}

// A message typed before Start installs the run context is kept pending and
// delivered once Start can start the sidecar, never as a failed row.
func TestSendBeforeRunContextIsDeliveredByStart(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	var starts int32
	orch := &fakeOrch{turns: make(chan string, 4)}
	startSidecar = func(ctx context.Context, opts claude.Options) (engineSession, error) {
		atomic.AddInt32(&starts, 1)
		return orch, nil
	}

	a := New("")
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)

	loop.do(t, func() { a.send("early") })
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "early" {
		t.Fatalf("items %+v", c.items)
	}
	if len(c.pending) != 1 || c.pending[0].text != "early" {
		t.Fatalf("pending %+v", c.pending)
	}
	if got := atomic.LoadInt32(&starts); got != 0 {
		t.Fatalf("a sidecar started without a run context: %d", got)
	}
	noFailureRow(t, c)

	// Start installs the run context and kicks queued chats.
	loop.do(t, func() {
		a.runCtx = context.Background()
		a.startPendingChatOrchestrators()
	})
	select {
	case got := <-orch.turns:
		if got != "early" {
			t.Fatalf("turn %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start never delivered the queued turn")
	}
	time.Sleep(50 * time.Millisecond)
	if len(c.pending) != 0 || c.items[0].Undelivered {
		t.Fatalf("after delivery pending=%+v undelivered=%v", c.pending, c.items[0].Undelivered)
	}
	if got := atomic.LoadInt32(&starts); got != 1 {
		t.Fatalf("sidecar starts = %d, want 1", got)
	}
	select {
	case got := <-orch.turns:
		t.Fatalf("the turn was delivered twice: %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	noFailureRow(t, c)
}
