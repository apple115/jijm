package app

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

// A chat whose engine no longer has its native session must not stay stuck on
// that id: the start is retried once without it, and the new session is handed
// the rows the old one had already seen.
func TestLostEngineSessionStartsANewOneWithTheRecentRows(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	oldStart := startEngineSession
	t.Cleanup(func() { startEngineSession = oldStart })
	attempts := make(chan engineStartAttempt, 4)
	startEngineSession = func(_ context.Context, _ chatengine.ID, _ claude.Options, resume, handoff string) (engineSession, error) {
		attempts <- engineStartAttempt{resume: resume, handoff: handoff}
		if resume != "" {
			return nil, fmt.Errorf("%w: no rollout found for thread id %s", chatengine.ErrSessionNotFound, resume)
		}
		return &fakeOrch{}, nil
	}
	a := New("")
	loop := newTestUILoop(a)
	defer loop.stop()
	a.runCtx = context.Background()
	c := a.active()
	c.meta.Engine = string(chatengine.Codex)
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "first question"},
		{ID: "r1", Kind: ChatAssistant, Text: "first answer"},
	}
	store := loadChatEngineStore()
	record := store.record(c.meta.ID)
	record.Engines[string(chatengine.Codex)] = chatEngineRef{ID: "gone", Through: "r1"}
	if err := saveChatEngineStore(store); err != nil {
		t.Fatal(err)
	}

	loop.do(t, func() { a.startChatOrchestrator(c) })

	first := waitAttempt(t, attempts)
	if first.resume != "gone" {
		t.Fatalf("first start resumed %q, want the stored id", first.resume)
	}
	second := waitAttempt(t, attempts)
	if second.resume != "" {
		t.Fatalf("retry still resumed the lost id %q", second.resume)
	}
	if second.handoff != "用户：first question\n助手：first answer" {
		t.Fatalf("new session handoff = %q", second.handoff)
	}
	if ref := a.chatEngineReference(c, chatengine.Codex); ref.ID != "" || ref.Through != "" {
		t.Fatalf("lost session kept: %+v", ref)
	}
}

// Recovering one engine's session leaves the chat's other engines alone, so a
// switch back to them still continues their own conversations.
func TestForgetEngineSessionLeavesTheOtherEnginesAlone(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	c := newChatState("engines", "")
	c.meta.Engine = string(chatengine.Codex)
	c.meta.SessionID = "claude-thread"
	store := loadChatEngineStore()
	record := store.record(c.meta.ID)
	record.Engines[string(chatengine.Codex)] = chatEngineRef{ID: "codex-thread", Through: "r9", Model: "gpt"}
	record.Engines[string(chatengine.Agy)] = chatEngineRef{ID: "agy-thread", Through: "r9"}
	if err := saveChatEngineStore(store); err != nil {
		t.Fatal(err)
	}

	a.forgetEngineSession(c, chatengine.Codex)

	if ref := a.chatEngineReference(c, chatengine.Codex); ref.ID != "" || ref.Through != "" {
		t.Fatalf("codex session kept: %+v", ref)
	}
	if ref := a.chatEngineReference(c, chatengine.Codex); ref.Model != "gpt" {
		t.Fatalf("codex model preference lost: %+v", ref)
	}
	if ref := a.chatEngineReference(c, chatengine.Agy); ref.ID != "agy-thread" {
		t.Fatalf("agy session cleared: %+v", ref)
	}
	if c.meta.SessionID != "claude-thread" {
		t.Fatalf("claude session cleared: %q", c.meta.SessionID)
	}

	a.forgetEngineSession(c, chatengine.Claude)
	if c.meta.SessionID != "" {
		t.Fatalf("claude session kept: %q", c.meta.SessionID)
	}
}

type engineStartAttempt struct{ resume, handoff string }

func waitAttempt(t *testing.T, attempts <-chan engineStartAttempt) engineStartAttempt {
	t.Helper()
	select {
	case got := <-attempts:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("the engine was never started")
		return engineStartAttempt{}
	}
}
