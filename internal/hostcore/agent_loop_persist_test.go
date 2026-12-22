package hostcore

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

type fakeLoopRuntimeChat struct {
	*fakeRuntimeChat
	refreshCalls atomic.Int32
}

func (f *fakeLoopRuntimeChat) RefreshCommands() error {
	f.refreshCalls.Add(1)
	f.events <- engine.Event{Kind: engine.Commands}
	return nil
}

func newLoopRuntimeFixture(t *testing.T, svc *localstore.Service, settings string, loop *sessionLoop, onTurnCompleted func(core.Chat, string, string, string, bool)) (*ChatRuntime, *[]*fakeLoopRuntimeChat, *[]runtimeStart) {
	t.Helper()
	fakes := &[]*fakeLoopRuntimeChat{}
	starts := &[]runtimeStart{}
	oldStart := startRuntimeSession
	startRuntimeSession = func(_ context.Context, start runtimeStart) (chatSession, error) {
		*starts = append(*starts, start)
		fake := &fakeLoopRuntimeChat{fakeRuntimeChat: newFakeRuntimeChatForEngine(start.id, "sess-loop")}
		*fakes = append(*fakes, fake)
		return fake, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })
	r := NewChatRuntime(SessionConfig{
		Docs:          svc,
		Context:       context.Background(),
		Post:          loop.post,
		Cwd:           t.TempDir(),
		Settings:      settings,
		Notice:        func(string, bool) {},
		TurnCompleted: onTurnCompleted,
	})
	return r, fakes, starts
}

// A Claude durable cron loop has to survive the host process restarting: the
// resumed Claude session still owns the job, so the host must restore the
// projection, warm that chat automatically, send initialize so Claude's cron
// scheduler actually starts, keep it from idling out, and persist the
// CronDelete that ends it.
func TestClaudeLoopSurvivesHostRestartAndKeepsSessionWarm(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-loop")
	settings := filepath.Join(t.TempDir(), "settings.json")

	loop1 := newSessionLoop()
	defer loop1.stop()
	r1, fakes1, _ := newLoopRuntimeFixture(t, svc, settings, loop1, nil)
	loop1.do(t, r1.Start)
	loop1.do(t, func() {
		if err := r1.Send(meta.ID, "hello", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop1, "first reply", func() bool {
		c := r1.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready && !c.busy()
	})
	fake1 := (*fakes1)[0]
	fake1.events <- engine.Event{
		Kind: engine.ToolStart, ToolID: "call-cron", ToolName: "CronCreate",
		Data: json.RawMessage(`{"cron":"0 0 */1 * *","prompt":"每日复盘","recurring":true,"durable":true}`),
	}
	fake1.events <- engine.Event{
		Kind: engine.ToolEnd, ToolID: "call-cron", Status: engine.Completed,
		Structured: json.RawMessage(`{"id":"cb7a1025","humanSchedule":"Every day at 00:00","recurring":true,"durable":true,"maxAgeMs":2592000000}`),
	}
	// Session-only CronCreate and ScheduleWakeup keep the live process warm,
	// but die when Claude exits and must not be persisted as zombie loops.
	fake1.events <- engine.Event{
		Kind: engine.ToolStart, ToolID: "call-session-cron", ToolName: "CronCreate",
		Data: json.RawMessage(`{"cron":"*/5 * * * *","prompt":"临时检查","recurring":true,"durable":false}`),
	}
	fake1.events <- engine.Event{
		Kind: engine.ToolEnd, ToolID: "call-session-cron", Status: engine.Completed,
		Structured: json.RawMessage(`{"id":"sess1234","humanSchedule":"Every 5 minutes","recurring":true,"durable":false,"maxAgeMs":2592000000}`),
	}
	fake1.events <- engine.Event{
		Kind: engine.ToolStart, ToolID: "call-wake", ToolName: "ScheduleWakeup",
		Data: json.RawMessage(`{"delaySeconds":120,"prompt":"动态巡检"}`),
	}
	fake1.events <- engine.Event{
		Kind: engine.ToolEnd, ToolID: "call-wake", Status: engine.Completed,
		Structured: json.RawMessage(`{"scheduledFor":` + jsonInt(time.Now().Add(2*time.Minute).UnixMilli()) + `}`),
	}
	var beforeRestartVersion uint64
	waitRuntime(t, loop1, "persisted loop", func() bool {
		st, err := r1.ChatAgentStatusSnapshot(meta.ID)
		if err != nil || len(st.Activities) != 3 {
			return false
		}
		beforeRestartVersion = st.Version
		return true
	})
	stored := loadRuntimeLoops(r1.loopStorePath())
	if got := stored[meta.ID]; len(got) != 1 || got[0].ID != "cb7a1025" || !got[0].Durable {
		t.Fatalf("persisted loops should contain only durable jobs: %+v", stored)
	}
	sessionID := r1.chat(meta.ID).meta.SessionID
	if sessionID == "" {
		t.Fatal("Claude session id was not saved by the first start")
	}
	loop1.do(t, r1.Stop)
	time.Sleep(2 * time.Millisecond)

	loop2 := newSessionLoop()
	defer loop2.stop()
	r2, fakes2, starts2 := newLoopRuntimeFixture(t, svc, settings, loop2, nil)
	loop2.do(t, r2.Start)
	waitRuntime(t, loop2, "warm resumed session initialized", func() bool {
		c := r2.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready && len(*fakes2) == 1 && (*fakes2)[0].refreshCalls.Load() == 1
	})
	if len(*starts2) != 1 || (*starts2)[0].opts.Resume != sessionID {
		t.Fatalf("host restart did not warm the loop chat with resume=%q: %+v", sessionID, *starts2)
	}
	// A second system/init (e.g. when a cron job fires) must not re-send initialize.
	fake2 := (*fakes2)[0]
	fake2.events <- engine.Event{Kind: engine.Started, SessionID: sessionID}
	st, err := r2.ChatAgentStatusSnapshot(meta.ID)
	if err != nil || len(st.Activities) != 1 || st.Activities[0].ID != "cb7a1025" {
		t.Fatalf("loop projection after restart = %+v, err=%v", st, err)
	}
	if st.Version <= beforeRestartVersion {
		t.Fatalf("version rolled back across host restart: before=%d after=%d", beforeRestartVersion, st.Version)
	}

	// Without the restored projection the idle sweep would close the resumed
	// Claude process after five minutes, before a daily loop could fire.
	loop2.do(t, func() {
		c := r2.chat(meta.ID)
		c.lastActivity = time.Now().Add(-runtimeIdleHibernate - time.Minute)
		r2.sweepIdleSessions(time.Now())
		if c.hibernated() || c.orch == nil {
			t.Fatal("a resumed chat with a live loop was hibernated")
		}
		if got := fake2.refreshCalls.Load(); got != 1 {
			t.Fatalf("initialize calls = %d, want 1", got)
		}
	})

	// CronDelete is matched by the job id, and removes the persisted row too.
	fake2.events <- engine.Event{
		Kind: engine.ToolStart, ToolID: "call-del", ToolName: "CronDelete",
		Data: json.RawMessage(`{"id":"cb7a1025"}`),
	}
	fake2.events <- engine.Event{Kind: engine.ToolEnd, ToolID: "call-del", Status: engine.Completed}
	fake2.events <- engine.Event{Kind: engine.Ended, SessionID: sessionID}
	waitRuntime(t, loop2, "loop deleted", func() bool {
		c := r2.chat(meta.ID)
		st, err := r2.ChatAgentStatusSnapshot(meta.ID)
		return err == nil && c != nil && !c.busy() && len(onlyKind(st.Activities, remote.ChatActivityLoop)) == 0
	})
	if stored := loadRuntimeLoops(r2.loopStorePath()); len(stored[meta.ID]) != 0 {
		t.Fatalf("deleted loop stayed persisted: %+v", stored)
	}
	loop2.do(t, func() {
		c := r2.chat(meta.ID)
		c.lastActivity = time.Now().Add(-runtimeIdleHibernate - time.Minute)
		r2.sweepIdleSessions(time.Now())
		if !c.hibernated() || c.orch != nil {
			t.Fatal("chat without loops was not hibernated")
		}
	})
	loop2.do(t, r2.Stop)
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// When a Claude loop or ScheduleWakeup fires on its own while no user turn is
// active, the runtime must mark the chat working, allow InterruptChat, queue
// concurrent user input until the loop turn ends, flush streamed text, mark
// unread, emit TurnCompleted, and then dispatch any queued user turn.
func TestAutonomousClaudeLoopTurnLifecycle(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-auto")
	settings := filepath.Join(t.TempDir(), "settings.json")

	var completedCount atomic.Int32
	var completedText atomic.Value
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newLoopRuntimeFixture(t, svc, settings, loop, func(_ core.Chat, _ string, state, lastText string, _ bool) {
		if state == "done" {
			completedCount.Add(1)
			completedText.Store(lastText)
		}
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "start", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "first turn done", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.ready && !c.busy()
	})
	loop.do(t, func() { r.MarkChatRead(meta.ID) })
	beforeCompleted := completedCount.Load()

	// Autonomous loop turn starts with TurnStart and streams delta text only.
	fake := (*fakes)[0]
	fake.events <- engine.Event{Kind: engine.TurnStart, Subtype: "schedule_wakeup"}
	fake.events <- engine.Event{Kind: engine.TextDelta, ReplyID: "as:auto-1:0", Text: "LOOP_PING"}
	waitRuntime(t, loop, "autonomous turn working", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.working && c.turnRunning() && len(c.streamItems) == 1
	})

	// InterruptChat must work during an autonomous turn, and a user message
	// sent mid-loop must wait in c.pending rather than colliding.
	loop.do(t, func() {
		if err := r.InterruptChat(meta.ID); err != nil {
			t.Fatalf("InterruptChat during autonomous turn: %v", err)
		}
		if err := r.Send(meta.ID, "follow-up", "", nil, nil); err != nil {
			t.Fatalf("Send during autonomous turn: %v", err)
		}
		c := r.chat(meta.ID)
		if len(c.pending) != 1 {
			t.Fatalf("expected follow-up queued behind autonomous turn, pending=%d", len(c.pending))
		}
	})

	// Finish the autonomous turn: streamed text flushes to history, unread sets,
	// TurnCompleted fires, and the queued follow-up turn starts and completes.
	fake.events <- engine.Event{Kind: engine.Ended, SessionID: "sess-loop"}
	waitRuntime(t, loop, "autonomous turn flushed and follow-up done", func() bool {
		c := r.chat(meta.ID)
		if c == nil || c.busy() || len(c.streamItems) != 0 {
			return false
		}
		items := stateItems(t, r, meta.ID)
		return hasAssistant(items, "LOOP_PING") && hasAssistant(items, "reply to follow-up")
	})
	if completedCount.Load() < beforeCompleted+2 {
		t.Fatalf("expected TurnCompleted for autonomous turn and follow-up: before=%d after=%d", beforeCompleted, completedCount.Load())
	}
}

func TestAutonomousSessionMissingClearsPersistedLoops(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-stale-loop")
	meta.SessionID = "missing-sess"
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(t.TempDir(), "settings.json")
	loopPath := filepath.Join(filepath.Dir(settings), "chat-loops.json")
	if err := saveRuntimeLoops(loopPath, map[string][]remote.ChatActivity{
		meta.ID: {{
			ID: "cb7a1025", Kind: remote.ChatActivityLoop, Tool: "CronCreate",
			Status: remote.ChatActivityPending, Durable: true,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newLoopRuntimeFixture(t, svc, settings, loop, nil)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	waitRuntime(t, loop, "warmed stale session", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready
	})
	(*fakes)[0].events <- engine.Event{
		Kind: engine.Ended, IsError: true, Subtype: "error_during_execution",
		Errors: []string{"No conversation found with session ID: missing-sess"},
	}
	waitRuntime(t, loop, "stale session cleared", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.orch == nil && c.meta.SessionID == "" && len(loadRuntimeLoops(loopPath)[meta.ID]) == 0
	})
}
