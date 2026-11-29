package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/core"
)

type idleFakeSession struct {
	closed atomic.Int32
}

func (*idleFakeSession) Turn(context.Context, string, ...claude.Image) error { return nil }
func (*idleFakeSession) Interrupt(context.Context) error                     { return nil }
func (*idleFakeSession) SetModel(string, int) error                          { return nil }
func (s *idleFakeSession) Close() error                                      { s.closed.Add(1); return nil }
func (*idleFakeSession) Events() <-chan claude.Message                       { return nil }

func idleTestApp(t *testing.T) (*App, *testUILoop) {
	t.Helper()
	a := New("")
	a.runCtx = context.Background()
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	return a, loop
}

func attachIdleChat(a *App, c *chatState) {
	a.chats = append(a.chats, c)
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
}

func TestIdleSweepHibernatesSilentClaudeChat(t *testing.T) {
	a, loop := idleTestApp(t)
	c := newChatState("chat 1", "")
	c.meta.SessionID = "sess-idle"
	orch := &idleFakeSession{}
	c.orch = orch
	attachIdleChat(a, c)

	now := time.Now()
	c.lastActivity = now.Add(-chatIdleHibernate - time.Minute)
	loop.do(t, func() { a.sweepIdleChats(now) })

	if c.orch != nil {
		t.Fatal("the idle sidecar was not detached")
	}
	deadline := time.Now().Add(2 * time.Second)
	for orch.closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := orch.closed.Load(); got != 1 {
		t.Fatalf("sidecar closes = %d, want 1", got)
	}
	if c.meta.SessionID != "sess-idle" {
		t.Fatalf("session id = %q, want it kept for resume", c.meta.SessionID)
	}
}

func TestIdleSweepSkipsChatsThatAreNotIdle(t *testing.T) {
	now := time.Now()
	old := now.Add(-chatIdleHibernate - time.Minute)
	tests := []struct {
		name  string
		setup func(*chatState)
	}{
		{name: "recent activity", setup: func(c *chatState) { c.lastActivity = now.Add(-time.Minute) }},
		{name: "working", setup: func(c *chatState) { c.orchWorking = true }},
		{name: "sending", setup: func(c *chatState) { c.sending = true }},
		{name: "pending turn", setup: func(c *chatState) { c.pending = []pendingTurn{{text: "hi"}} }},
		{name: "queued turn", setup: func(c *chatState) { c.orchQueued = 1 }},
		{name: "bot chat", setup: func(c *chatState) { c.meta.Role = core.ChatRoleBot }},
		{name: "other engine", setup: func(c *chatState) { c.meta.Engine = "pi" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, loop := idleTestApp(t)
			c := newChatState("chat 1", "")
			orch := &idleFakeSession{}
			c.orch = orch
			c.lastActivity = old
			tt.setup(c)
			attachIdleChat(a, c)

			loop.do(t, func() { a.sweepIdleChats(now) })
			if c.orch == nil {
				t.Fatal("a chat that is not idle was hibernated")
			}
			if got := orch.closed.Load(); got != 0 {
				t.Fatalf("sidecar closes = %d, want 0", got)
			}
		})
	}
}

func TestIdleLoopHibernatesWithoutAnotherTrigger(t *testing.T) {
	oldEvery := chatIdleSweepEvery
	t.Cleanup(func() { chatIdleSweepEvery = oldEvery })
	chatIdleSweepEvery = 10 * time.Millisecond

	a, loop := idleTestApp(t)
	c := newChatState("chat 1", "")
	c.orch = &idleFakeSession{}
	c.lastActivity = time.Now().Add(-chatIdleHibernate - time.Minute)
	attachIdleChat(a, c)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go a.idleLoop(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for {
		var detached bool
		loop.do(t, func() { detached = c.orch == nil })
		if detached {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the idle loop never hibernated the silent chat")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestHibernatedChatResumesOnNextSend(t *testing.T) {
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	resume := make(chan string, 4)
	restarted := &fakeOrch{turns: make(chan string, 4)}
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		resume <- opts.Resume
		return restarted, nil
	}

	a, loop := idleTestApp(t)
	c := newChatState("chat 1", "")
	c.meta.SessionID = "sess-42"
	c.orch = &idleFakeSession{}
	attachIdleChat(a, c)

	now := time.Now()
	c.lastActivity = now.Add(-chatIdleHibernate - time.Minute)
	loop.do(t, func() { a.sweepIdleChats(now) })
	if c.orch != nil {
		t.Fatal("the idle sidecar was not detached")
	}
	loop.do(t, func() { a.send("hello") })
	select {
	case got := <-resume:
		if got != "sess-42" {
			t.Fatalf("restart resume = %q, want sess-42", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the hibernated chat never restarted")
	}
	select {
	case got := <-restarted.turns:
		if got != "hello" {
			t.Fatalf("turn %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the turn never reached the restarted sidecar")
	}
}
