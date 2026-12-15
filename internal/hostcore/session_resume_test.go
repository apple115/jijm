package hostcore

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"jijm/internal/chatengine"
	"jijm/internal/core"
	"jijm/internal/engine"
)

// A chat whose engine no longer has its native session must not keep that id:
// the host drops it, and the next turn starts a new session instead of failing
// on the same id forever.
func TestLostEngineSessionIsForgottenSoTheNextTurnStartsANewOne(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-resume")
	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	r, fakes, starts := newFakeSessionRuntime(t, svc, loop)
	t.Cleanup(func() { loop.do(t, r.Stop) })

	oldStart := startRuntimeSession
	startRuntimeSession = func(_ context.Context, start runtimeStart) (chatSession, error) {
		*starts = append(*starts, start)
		if start.opts.Resume != "" {
			return nil, fmt.Errorf("%w: no rollout found for thread id %s", chatengine.ErrSessionNotFound, start.opts.Resume)
		}
		fake := newFakeRuntimeChat("sess-new")
		*fakes = append(*fakes, fake)
		return fake, nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	loop.do(t, func() {
		c := r.chat(meta.ID)
		c.meta.Engine = string(engine.Codex)
		store := loadRuntimeEngineStore(r.settingsPath())
		record := store.record(meta.ID)
		record.Engines[string(engine.Codex)] = runtimeEngineRef{ID: "gone", Through: "r1"}
		record.Engines[string(engine.Agy)] = runtimeEngineRef{ID: "agy-thread"}
		if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
			t.Fatal(err)
		}
	})

	loop.do(t, func() { _ = r.Send(meta.ID, "hello", "", nil, nil) })
	waitRuntime(t, loop, "the failed start", func() bool {
		c := r.chat(meta.ID)
		return c != nil && !c.starting && c.orch == nil
	})
	if len(*starts) != 1 || (*starts)[0].opts.Resume != "gone" {
		t.Fatalf("first start = %+v", *starts)
	}
	// The lost id is gone, the chat's other engines keep theirs.
	record := loadRuntimeEngineStore(r.settingsPath()).record(meta.ID)
	if ref := record.Engines[string(engine.Codex)]; ref.ID != "" || ref.Through != "" {
		t.Fatalf("codex session kept: %+v", ref)
	}
	if ref := record.Engines[string(engine.Agy)]; ref.ID != "agy-thread" {
		t.Fatalf("agy session cleared: %+v", ref)
	}

	loop.do(t, func() { _ = r.Send(meta.ID, "try again", "", nil, nil) })
	waitRuntime(t, loop, "the retried turn", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready && !c.sending && !c.working
	})
	if len(*starts) != 2 {
		t.Fatalf("starts = %d, want the retry to reach the engine", len(*starts))
	}
	if resume := (*starts)[1].opts.Resume; resume != "" {
		t.Fatalf("retry resumed the lost id %q", resume)
	}
	noticed := false
	for _, item := range stateItems(t, r, meta.ID) {
		if item.Kind == core.ChatNotice && strings.Contains(item.Text, "已自动开始新会话") {
			noticed = true
		}
	}
	if !noticed {
		t.Fatalf("the person was not told the session was restarted: %+v", stateItems(t, r, meta.ID))
	}
}

// Claude keeps its id in the chat row, so the same recovery has to clear that
// field and the workspace document, not the engine store.
func TestLostClaudeSessionIsClearedFromTheChatRow(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-claude-resume")
	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	t.Cleanup(func() { loop.do(t, r.Stop) })

	loop.do(t, func() {
		c := r.chat(meta.ID)
		if c == nil {
			t.Fatal("the chat did not load")
		}
		c.meta.SessionID = "claude-thread"
		r.sessionGone(c)
		if c.meta.SessionID != "" {
			t.Fatalf("claude session kept: %q", c.meta.SessionID)
		}
	})
}
