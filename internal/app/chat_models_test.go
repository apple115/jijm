package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

func TestModelChangeRebuildsIdleClaudeModelWithResume(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 3)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return &fakeOrch{}, nil
	}
	a := New("")
	a.runCtx = context.Background()
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.meta.SessionID = "saved-session"
	c.orchModel = "claude-sonnet-wire"
	c.orch = &fakeOrch{}

	a.setChatModel(c, "codex/gpt-6.1-sol[1m]")
	opts := waitOptions(t, started)
	if opts.Model != "codex/gpt-6.1-sol[1m]" || opts.Resume != "saved-session" {
		t.Fatalf("rebuild options %+v", opts)
	}
	waitCallback(t, posted)
	if c.meta.SessionID != "saved-session" || c.meta.Model != "codex/gpt-6.1-sol[1m]" {
		t.Fatalf("rebuild lost the session or selection: %+v", c.meta)
	}
}

func TestWorkingModelChangeDefersRebuildToTurnEnd(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 3)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return &fakeOrch{}, nil
	}
	a := New("")
	a.runCtx = context.Background()
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	c.meta.SessionID = "saved-session"
	c.orchModel = "old-wire"
	c.orchWorking = true
	c.orch = &fakeOrch{}

	a.setChatModel(c, "opus")
	select {
	case <-started:
		t.Fatal("a working chat was restarted before turn_end")
	case <-time.After(50 * time.Millisecond):
	}

	a.onClaudeFor(c, claude.Message{Type: "turn_end", Subtype: "success"})
	opts := waitOptions(t, started)
	if opts.Model != "opus" || opts.Resume != "saved-session" {
		t.Fatalf("deferred rebuild options %+v", opts)
	}
	waitCallback(t, posted)
}

func TestModelCorrectionKeepsAQueuedChat(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, context.Canceled
	}
	a := New("")
	a.runCtx = context.Background()
	c := a.active()
	c.orch = &fakeOrch{}
	c.orchModel = "old-wire"
	c.orchQueued = 1
	c.pending = []pendingTurn{{text: "queued", images: []ChatImage{{Name: "shot.png"}}, id: "u1"}}
	c.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "queued"}}

	a.setChatModel(c, "opus")
	select {
	case <-started:
		t.Fatal("a chat with turns still queued was restarted")
	case <-time.After(50 * time.Millisecond):
	}
	if len(c.pending) != 1 || len(c.pending[0].images) != 1 || len(c.items) != 1 || c.orchQueued != 1 {
		t.Fatalf("queued work was lost: %+v %+v", c.pending, c.items)
	}
}

func TestModelStatusDoesNotReportAliasAsDifferent(t *testing.T) {
	a, chat, _ := composerFixture(t)
	chat.meta.Model = "sonnet"
	chat.currentModel = "claude-sonnet-resolved"
	_, tip := a.modelStatus(chat)
	if strings.Contains(tip, "SDK 当前值") {
		t.Fatalf("alias and its resolved id reported as a difference: %q", tip)
	}

	chat.meta.Model = ""
	a.cfg.Model = ""
	_, tip = a.modelStatus(chat)
	if !strings.Contains(tip, "SDK 当前值") {
		t.Fatalf("actual model hidden for the default selection: %q", tip)
	}
}
