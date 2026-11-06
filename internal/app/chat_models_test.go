package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

type modelCall struct {
	model     string
	requestID int
}

// modelGateSession records set_model calls and can hold them until the test
// releases the gate, like a sidecar still writing a slow control.
type modelGateSession struct {
	calls chan modelCall
	turns chan string
	gate  chan struct{}
}

func (s *modelGateSession) SetModel(model string, requestID int) error {
	s.calls <- modelCall{model: model, requestID: requestID}
	if s.gate != nil {
		<-s.gate
	}
	return nil
}

func (s *modelGateSession) Turn(context.Context, string, ...claude.Image) error {
	if s.turns != nil {
		s.turns <- "turn"
	}
	return nil
}

func (*modelGateSession) Interrupt(context.Context) error { return nil }
func (*modelGateSession) Close() error                    { return nil }
func (*modelGateSession) Events() <-chan claude.Message   { return nil }

// A turn sent right after a model click must not overtake the set_model
// command: the sidecar only waits for controls it has already read.
func TestChatModelWritePrecedesFollowingTurn(t *testing.T) {
	for _, queued := range []bool{false, true} {
		a := New("")
		c := a.active()
		gate := make(chan struct{})
		s := &modelGateSession{calls: make(chan modelCall, 1), turns: make(chan string, 1), gate: gate}
		c.orch = s
		c.generation = 2
		a.setChatModel(c, "opus")
		call := <-s.calls
		if call.model != "opus" || call.requestID != c.modelSeq {
			t.Fatalf("set_model call %+v seq %d", call, c.modelSeq)
		}
		if queued {
			c.pending = []pendingTurn{{text: "queued input"}}
			a.flushChatPending(c, s, c.generation)
		} else {
			a.send("direct input")
		}
		select {
		case <-s.turns:
			t.Fatal("turn overtook the pending model write")
		case <-time.After(50 * time.Millisecond):
		}
		close(gate)
		select {
		case <-s.turns:
		case <-time.After(2 * time.Second):
			t.Fatal("turn never followed the model write")
		}
		if !c.modelPending || c.orchModel == "opus" {
			t.Fatal("model write alone claimed the switch")
		}
	}
}

func TestCrossProviderModelChangeRebuildsIdleSidecar(t *testing.T) {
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
	live := &capabilitySession{models: make(chan string, 2)}
	c.orch = live

	a.setChatModel(c, "codex/gpt-6.1-sol[1m]")
	select {
	case got := <-live.models:
		t.Fatalf("cross-provider change used set_model %q", got)
	case <-time.After(50 * time.Millisecond):
	}
	opts := waitOptions(t, started)
	if opts.Model != "codex/gpt-6.1-sol[1m]" || opts.Resume != "saved-session" {
		t.Fatalf("rebuild options %+v", opts)
	}
	waitCallback(t, posted)
	if c.meta.SessionID != "saved-session" || c.meta.Model != "codex/gpt-6.1-sol[1m]" {
		t.Fatalf("rebuild lost the session or selection: %+v", c.meta)
	}
}

func TestModelFailureRollsBackAndRebuildsOnceWhenIdle(t *testing.T) {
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
	c.meta.Model = "old"
	c.orchModel, c.currentModel = "old-wire", "old-wire"
	c.draft = "kept draft"
	c.images = []ChatImage{{Name: "shot.png"}}
	c.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "history"}}
	live := &capabilitySession{models: make(chan string, 1)}
	c.orch = live

	a.setChatModel(c, "opus")
	seq := c.modelSeq
	<-live.models
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_model", RequestID: seq, Error: "model rejected"})

	// The correction restart clears currentModel until the new process
	// reports its init, but the failed selection never becomes confirmed.
	if c.orchModel != "old-wire" || c.currentModel == "opus" {
		t.Fatalf("failure did not restore the confirmed model: %+v", c)
	}
	if c.modelPending || !strings.Contains(c.modelError, "model rejected") {
		t.Fatalf("failure state %+v", c)
	}
	opts := waitOptions(t, started)
	if opts.Model != "opus" || opts.Resume != "saved-session" {
		t.Fatalf("correction options %+v", opts)
	}
	waitCallback(t, posted)
	if c.draft != "kept draft" || len(c.images) != 1 || len(c.items) != 1 || c.meta.SessionID != "saved-session" {
		t.Fatalf("correction lost chat state: draft=%q images=%v items=%v", c.draft, c.images, c.items)
	}
	if c.modelRestarts != 1 {
		t.Fatalf("restart count %d", c.modelRestarts)
	}

	// A second failure for the same selection must not rebuild again.
	c.orch = &capabilitySession{models: make(chan string, 1)}
	c.orchModel = "old-wire"
	c.modelSeq++
	c.modelPending = true
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_model", RequestID: c.modelSeq, Error: "still rejected"})
	select {
	case <-started:
		t.Fatal("the same selection rebuilt the sidecar twice")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWorkingModelFailureDefersRebuildToTurnEnd(t *testing.T) {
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
	live := &capabilitySession{models: make(chan string, 1)}
	c.orch = live

	a.setChatModel(c, "opus")
	seq := c.modelSeq
	<-live.models
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_model", RequestID: seq, Error: "model rejected"})
	select {
	case <-started:
		t.Fatal("a working chat was restarted for a model failure")
	case <-time.After(50 * time.Millisecond):
	}

	c.orchWorking = false
	a.onClaudeFor(c, claude.Message{Type: "turn_end", Subtype: "success"})
	opts := waitOptions(t, started)
	if opts.Model != "opus" || opts.Resume != "saved-session" {
		t.Fatalf("deferred correction options %+v", opts)
	}
	waitCallback(t, posted)
}

// turn_end can arrive before a set_model acknowledgement. The pending
// selection must wait for that answer instead of being restarted into
// existence and losing a late failure.
func TestPendingModelAckSurvivesTurnEnd(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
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
	live := &capabilitySession{models: make(chan string, 1)}
	c.orch = live

	a.setChatModel(c, "opus")
	seq := c.modelSeq
	<-live.models
	c.orchWorking = false
	a.onClaudeFor(c, claude.Message{Type: "turn_end", Subtype: "success"})
	select {
	case opts := <-started:
		t.Fatalf("turn_end restarted with an unacknowledged model: %+v", opts)
	case <-time.After(50 * time.Millisecond):
	}
	if !c.modelPending || c.orchModel != "old-wire" || c.currentModel != "" {
		t.Fatalf("pending model was confirmed early: %+v", c)
	}

	// The late failure still rolls back and corrects once, now idle.
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_model", RequestID: seq, Error: "model rejected"})
	opts := waitOptions(t, started)
	if opts.Model != "opus" || opts.Resume != "saved-session" {
		t.Fatalf("correction options %+v", opts)
	}
	waitCallback(t, posted)
	if c.modelPending || c.modelError == "" {
		t.Fatalf("failure was swallowed by the correction: %+v", c)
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

	// With no override, the actual model is worth showing.
	chat.meta.Model = ""
	a.cfg.Model = ""
	_, tip = a.modelStatus(chat)
	if !strings.Contains(tip, "SDK 当前值") {
		t.Fatalf("actual model hidden for the default selection: %q", tip)
	}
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
	c.modelSeq, c.modelPending = 1, true
	c.orchQueued = 1
	c.pending = []pendingTurn{{text: "queued", images: []ChatImage{{Name: "shot.png"}}, id: "u1"}}
	c.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "queued"}}

	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_model", RequestID: 1, Error: "model rejected"})
	select {
	case <-started:
		t.Fatal("a chat with turns still in the sidecar queue was restarted")
	case <-time.After(50 * time.Millisecond):
	}
	if len(c.pending) != 1 || len(c.pending[0].images) != 1 || len(c.items) != 1 || c.orchQueued != 1 {
		t.Fatalf("queued work was lost: %+v %+v", c.pending, c.items)
	}
	if c.modelRestarts != 0 {
		t.Fatal("a deferred correction consumed the restart budget")
	}
}

func TestComposerModelStatusShowsConfirmedModel(t *testing.T) {
	a, chat, tt := composerFixture(t)
	a.cfg.Model = "sonnet"
	chat.meta.Model = "opus"
	chat.currentModel = "claude-sonnet-resolved"
	chat.modelPending = true
	tt.Frame()
	if !tt.HasText("Sonnet") || tt.HasText("Opus") {
		t.Fatalf("pending selection was shown as applied: %q", tt.Texts())
	}
	label, tip := a.modelStatus(chat)
	if label != "Sonnet" || !strings.Contains(tip, "等待 SDK 确认") {
		t.Fatalf("pending status %q %q", label, tip)
	}

	chat.modelPending = false
	chat.modelError = "model rejected"
	tt.Frame()
	label, tip = a.modelStatus(chat)
	if label != "Sonnet" || !strings.Contains(tip, "model rejected") {
		t.Fatalf("failure status %q %q", label, tip)
	}
	if !tt.HasText("Sonnet") || tt.HasText("Opus") {
		t.Fatalf("failed selection was shown as applied: %q", tt.Texts())
	}
}
