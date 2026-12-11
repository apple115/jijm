package hostcore

import (
	"context"
	"testing"
	"time"
)

func idleRuntimeFixture(t *testing.T) (*ChatRuntime, *sessionLoop, *fakeRuntimeChat, string) {
	t.Helper()
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-idle")
	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	t.Cleanup(func() { loop.do(t, r.Stop) })

	loop.do(t, func() { _ = r.Send(meta.ID, "hello", "", nil) })
	waitRuntime(t, loop, "the first turn", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready &&
			!c.sending && !c.working && len(c.pending) == 0
	})
	if len(*fakes) != 1 {
		t.Fatalf("sessions started = %d, want 1", len(*fakes))
	}
	return r, loop, (*fakes)[0], meta.ID
}

func TestIdleSweepClosesSilentRuntimeSession(t *testing.T) {
	r, loop, fake, chatID := idleRuntimeFixture(t)

	var detached bool
	loop.do(t, func() {
		c := r.chat(chatID)
		c.lastActivity = time.Now().Add(-runtimeIdleHibernate - time.Minute)
		r.sweepIdleSessions(time.Now())
		detached = c.orch == nil
	})
	if !detached {
		t.Fatal("the idle session was not closed")
	}

	fake.mu.Lock()
	closed := fake.closed
	fake.mu.Unlock()
	if !closed {
		t.Fatal("the idle session process was not closed")
	}
	c := r.chat(chatID)
	if c.meta.SessionID == "" {
		t.Fatal("the session id was dropped, so resume cannot work")
	}
	if !c.hibernated {
		t.Fatal("a reclaimed engine was not reported as hibernated")
	}
}

func TestIdleSweepKeepsBusyRuntimeSession(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(*runtimeSession)
	}{
		{name: "working", setup: func(c *runtimeSession) { c.working = true }},
		{name: "sending", setup: func(c *runtimeSession) { c.sending = true }},
		{name: "pending", setup: func(c *runtimeSession) { c.pending = append(c.pending, runtimePending{text: "next"}) }},
		{name: "recent", setup: func(c *runtimeSession) { c.lastActivity = time.Now() }},
		{name: "bot chat", setup: func(c *runtimeSession) { c.meta.Role = "bot" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, loop, fake, chatID := idleRuntimeFixture(t)
			var kept bool
			loop.do(t, func() {
				c := r.chat(chatID)
				c.lastActivity = time.Now().Add(-runtimeIdleHibernate - time.Minute)
				tt.setup(c)
				r.sweepIdleSessions(time.Now())
				kept = c.orch != nil
			})
			if !kept {
				t.Fatal("a session that is not idle was closed")
			}
			fake.mu.Lock()
			closed := fake.closed
			fake.mu.Unlock()
			if closed {
				t.Fatal("the session process was closed")
			}
			if c := r.chat(chatID); c.hibernated {
				t.Fatal("a session that is not idle was reported as hibernated")
			}
		})
	}
}

func TestHibernatedEngineShowsInEveryProjection(t *testing.T) {
	r, loop, _, chatID := idleRuntimeFixture(t)
	loop.do(t, func() {
		c := r.chat(chatID)
		c.lastActivity = time.Now().Add(-runtimeIdleHibernate - time.Minute)
		r.sweepIdleSessions(time.Now())
		for _, states := range [][]ChatListState{r.ListState(), r.SummaryListState()} {
			snap := WorkspaceSnapshot(1, nil, nil, states)
			if len(snap.Chats) != 1 || !snap.Chats[0].Hibernated {
				t.Fatalf("chat summary = %+v, want hibernated", snap.Chats)
			}
		}
	})

	// The next turn starts the engine again, so the flag clears at the request
	// rather than when the first frame arrives: the row wakes as it is sent.
	loop.do(t, func() {
		if err := r.Send(chatID, "again", "", nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if c := r.chat(chatID); c.hibernated {
			t.Fatal("the resumed engine still reports hibernated")
		}
		for _, states := range [][]ChatListState{r.ListState(), r.SummaryListState()} {
			snap := WorkspaceSnapshot(2, nil, nil, states)
			if len(snap.Chats) != 1 || snap.Chats[0].Hibernated {
				t.Fatalf("resumed chat summary = %+v, want a warm engine", snap.Chats)
			}
		}
	})
}

func TestHibernatedRuntimeSessionResumesOnNextSend(t *testing.T) {
	r, loop, _, chatID := idleRuntimeFixture(t)
	var resume string
	loop.do(t, func() {
		c := r.chat(chatID)
		resume = c.meta.SessionID
		c.lastActivity = time.Now().Add(-runtimeIdleHibernate - time.Minute)
		r.sweepIdleSessions(time.Now())
	})

	oldStart := startRuntimeSession
	starts := make(chan runtimeStart, 2)
	startRuntimeSession = func(ctx context.Context, start runtimeStart) (chatSession, error) {
		starts <- start
		return oldStart(ctx, start)
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	loop.do(t, func() { _ = r.Send(chatID, "again", "", nil) })
	select {
	case start := <-starts:
		if start.opts.Resume != resume {
			t.Fatalf("restart resume = %q, want %q", start.opts.Resume, resume)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the hibernated session never restarted")
	}
	waitRuntime(t, loop, "the resumed turn", func() bool {
		c := r.chat(chatID)
		return c != nil && !c.sending && !c.working && len(c.pending) == 0
	})
}
