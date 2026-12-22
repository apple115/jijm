package hostcore

import (
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/remote"
)

func idleRuntimeFixture(t *testing.T, id engine.ID) (*ChatRuntime, *sessionLoop, *fakeRuntimeChat, *[]runtimeStart, string) {
	t.Helper()
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-idle")
	if id != engine.Claude {
		meta.Engine = string(id)
		if err := svc.UpdateChatFields(meta); err != nil {
			t.Fatal(err)
		}
	}
	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	r, fakes, starts := newFakeSessionRuntime(t, svc, loop)
	t.Cleanup(func() { loop.do(t, r.Stop) })

	loop.do(t, func() { _ = r.Send(meta.ID, "hello", "", nil, nil) })
	waitRuntime(t, loop, "the first turn", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready &&
			!c.sending && !c.working && len(c.pending) == 0
	})
	if len(*fakes) != 1 {
		t.Fatalf("sessions started = %d, want 1", len(*fakes))
	}
	return r, loop, (*fakes)[0], starts, meta.ID
}

func TestIdleSweepClosesAndResumesEachEngine(t *testing.T) {
	for _, id := range []engine.ID{engine.Claude, engine.Codex, engine.Agy, engine.Pi} {
		t.Run(string(id), func(t *testing.T) {
			r, loop, fake, starts, chatID := idleRuntimeFixture(t, id)
			loop.do(t, func() {
				c := r.chat(chatID)
				due := c.lastActivity.Add(5 * time.Minute)
				r.sweepIdleSessions(due.Add(-time.Second))
				if c.hibernated() || c.orch == nil {
					t.Error("engine reclaimed too early")
				}
				r.sweepIdleSessions(due)
				if !c.hibernated() || c.orch != nil {
					t.Error("engine still attached after five idle minutes")
				}
			})
			fake.mu.Lock()
			closed := fake.closed
			fake.mu.Unlock()
			if !closed {
				t.Fatal("idle engine was not closed")
			}

			loop.do(t, func() {
				if err := r.Send(chatID, "again", "", nil, nil); err != nil {
					t.Error(err)
				}
			})
			waitRuntime(t, loop, "the resumed turn", func() bool {
				c := r.chat(chatID)
				return c.ready && !c.busy() && len(c.pending) == 0
			})
			if len(*starts) != 2 {
				t.Fatalf("sessions started = %d, want 2", len(*starts))
			}
			if start := (*starts)[1]; start.id != id || start.opts.Resume != "sess-runtime" {
				t.Fatalf("resumed %s session %q, want %s session sess-runtime", start.id, start.opts.Resume, id)
			}
		})
	}
}

func TestIdleSweepKeepsBusyRuntimeSession(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(*runtimeSession)
	}{
		{name: "starting", setup: func(c *runtimeSession) { c.starting = true }},
		{name: "permission", setup: func(c *runtimeSession) {
			c.items = []core.ChatItem{{Kind: core.ChatPermission, PermissionState: core.PermissionPending}}
		}},
		{name: "question", setup: func(c *runtimeSession) {
			c.items = []core.ChatItem{{Kind: core.ChatPermission, PermissionState: core.PermissionPending, Questions: []core.ChatQuestion{{}}}}
		}},
		{name: "background task", setup: func(c *runtimeSession) {
			c.agentStatus.tasks = []remote.ChatActivity{{Status: remote.ChatActivityRunning}}
		}},
		{name: "working", setup: func(c *runtimeSession) { c.working = true }},
		{name: "sending", setup: func(c *runtimeSession) { c.sending = true }},
		{name: "pending", setup: func(c *runtimeSession) { c.pending = append(c.pending, runtimePending{text: "next"}) }},
		{name: "recent", setup: func(c *runtimeSession) { c.lastActivity = time.Now() }},
		{name: "bot chat", setup: func(c *runtimeSession) { c.meta.Role = "bot" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, loop, fake, _, chatID := idleRuntimeFixture(t, engine.Pi)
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
			if c := r.chat(chatID); c.hibernated() {
				t.Fatal("a session that is not idle was reported as hibernated")
			}
		})
	}
}

func TestHibernatedEngineShowsInEveryProjection(t *testing.T) {
	r, loop, _, _, chatID := idleRuntimeFixture(t, engine.Claude)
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
		if err := r.Send(chatID, "again", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if c := r.chat(chatID); c.hibernated() {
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

func TestChatWithoutResidentEngineReportsHibernated(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-cold")
	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	t.Cleanup(func() { loop.do(t, r.Stop) })
	loop.do(t, r.Start)

	check := func(want bool) {
		t.Helper()
		loop.do(t, func() {
			for _, states := range [][]ChatListState{r.ListState(), r.SummaryListState()} {
				snap := WorkspaceSnapshot(1, nil, nil, states)
				if len(snap.Chats) != 1 || snap.Chats[0].Hibernated != want {
					t.Fatalf("chat summary = %+v, want hibernated=%v", snap.Chats, want)
				}
			}
		})
	}
	// A chat this host has never started has no engine process resident.
	check(true)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "hello", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "the cold chat to start", func() bool {
		c := r.chat(meta.ID)
		return c != nil && len(*fakes) == 1 && c.ready && !c.busy()
	})
	check(false)

	loop.do(t, func() {
		c := r.chat(meta.ID)
		c.lastActivity = time.Now().Add(-runtimeIdleHibernate - time.Minute)
		r.sweepIdleSessions(time.Now())
	})
	check(true)
}
