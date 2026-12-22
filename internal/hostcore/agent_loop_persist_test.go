package hostcore

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/engine"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

func newLoopRuntimeFixture(t *testing.T, svc *localstore.Service, settings string, loop *sessionLoop) (*ChatRuntime, *[]*fakeRuntimeChat, *[]runtimeStart) {
	t.Helper()
	fakes := &[]*fakeRuntimeChat{}
	starts := &[]runtimeStart{}
	oldStart := startRuntimeSession
	startRuntimeSession = func(_ context.Context, start runtimeStart) (chatSession, error) {
		*starts = append(*starts, start)
		fake := newFakeRuntimeChatForEngine(start.id, "sess-loop")
		*fakes = append(*fakes, fake)
		return fake, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })
	r := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Context:  context.Background(),
		Post:     loop.post,
		Cwd:      t.TempDir(),
		Settings: settings,
		Notice:   func(string, bool) {},
	})
	return r, fakes, starts
}

// A Claude cron loop has to survive the host process restarting: the resumed
// Claude session still owns the job, so the host must restore the projection,
// warm that chat automatically, keep it from idling out, and persist the
// CronDelete that ends it.
func TestClaudeLoopSurvivesHostRestartAndKeepsSessionWarm(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-loop")
	settings := filepath.Join(t.TempDir(), "settings.json")

	loop1 := newSessionLoop()
	defer loop1.stop()
	r1, fakes1, _ := newLoopRuntimeFixture(t, svc, settings, loop1)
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
	waitRuntime(t, loop1, "persisted loop", func() bool {
		st, err := r1.ChatAgentStatusSnapshot(meta.ID)
		return err == nil && len(st.Activities) == 1 && st.Activities[0].ID == "cb7a1025"
	})
	stored := loadRuntimeLoops(r1.loopStorePath())
	if got := stored[meta.ID]; len(got) != 1 || got[0].ID != "cb7a1025" {
		t.Fatalf("persisted loops = %+v", stored)
	}
	sessionID := r1.chat(meta.ID).meta.SessionID
	if sessionID == "" {
		t.Fatal("Claude session id was not saved by the first start")
	}
	loop1.do(t, r1.Stop)

	loop2 := newSessionLoop()
	defer loop2.stop()
	r2, fakes2, starts2 := newLoopRuntimeFixture(t, svc, settings, loop2)
	loop2.do(t, r2.Start)
	waitRuntime(t, loop2, "warm resumed session", func() bool {
		c := r2.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready
	})
	if len(*starts2) != 1 || (*starts2)[0].opts.Resume != sessionID {
		t.Fatalf("host restart did not warm the loop chat with resume=%q: %+v", sessionID, *starts2)
	}
	st, err := r2.ChatAgentStatusSnapshot(meta.ID)
	if err != nil || len(st.Activities) != 1 || st.Activities[0].ID != "cb7a1025" {
		t.Fatalf("loop projection after restart = %+v, err=%v", st, err)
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
	})

	// CronDelete is matched by the job id, and removes the persisted row too.
	fake2 := (*fakes2)[0]
	fake2.events <- engine.Event{
		Kind: engine.ToolStart, ToolID: "call-del", ToolName: "CronDelete",
		Data: json.RawMessage(`{"id":"cb7a1025"}`),
	}
	fake2.events <- engine.Event{Kind: engine.ToolEnd, ToolID: "call-del", Status: engine.Completed}
	waitRuntime(t, loop2, "loop deleted", func() bool {
		st, err := r2.ChatAgentStatusSnapshot(meta.ID)
		return err == nil && len(onlyKind(st.Activities, remote.ChatActivityLoop)) == 0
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
}
