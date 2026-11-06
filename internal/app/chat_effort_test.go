package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/claude"
)

type effortCall struct {
	value string
	seq   int
}
type effortSession struct {
	fakeOrch
	calls    chan effortCall
	messages chan claude.Message
	gate     <-chan struct{}
	err      error
}

func (s *effortSession) SetEffort(value string, seq int) error {
	if s.gate != nil {
		<-s.gate
	}
	s.calls <- effortCall{value, seq}
	return s.err
}
func (s *effortSession) Events() <-chan claude.Message { return s.messages }
func waitEffort(t *testing.T, calls <-chan effortCall) effortCall {
	t.Helper()
	select {
	case v := <-calls:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("effort write missing")
	}
	return effortCall{}
}
func effortPtr(v string) *string { return &v }

func TestEffortPersistsPerChatAndSwitches(t *testing.T) {
	waitSettings()
	settingsFile(t)
	a := New("")
	first := a.active()
	second := newChatState("second", "")
	a.chats = append(a.chats, second)
	a.setChatEffort(first, "max")
	a.setChatEffort(second, "low")
	store := &chatDocStore{}
	if _, err := SaveChats(context.Background(), store, a.chatMetas(), 0, nil); err != nil {
		t.Fatal(err)
	}
	chats, _, err := LoadChats(context.Background(), store)
	if err != nil || len(chats) != 2 || chats[0].Effort != "max" || chats[1].Effort != "low" {
		t.Fatalf("saved %+v: %v", chats, err)
	}
	a.selectChat(second.meta.ID)
	if label, _ := effortStatus(a.active()); label != "low" {
		t.Fatal(label)
	}
	a.selectChat(first.meta.ID)
	if label, _ := effortStatus(a.active()); label != "max" {
		t.Fatal(label)
	}
	a.setChatEffort(first, "")
	raw, _ := json.Marshal(first.meta)
	if strings.Contains(string(raw), `"effort"`) {
		t.Fatal(string(raw))
	}
	a.setChatEffort(first, "invalid")
	if first.meta.Effort != "" {
		t.Fatal("invalid selection persisted")
	}
}

func TestEffortBusyKeepsQueueAndWaitsForMatchingAck(t *testing.T) {
	a := New("")
	c := a.active()
	s := &effortSession{calls: make(chan effortCall, 3)}
	c.orch, c.generation, c.orchWorking, c.orchQueued = s, 4, true, 2
	c.pending = []pendingTurn{{text: "queued", images: []ChatImage{{Name: "attachment.png"}}}}
	c.effortKnown, c.effortEffective = true, effortPtr("medium")
	a.setChatEffort(c, "high")
	a.setChatEffort(c, "max")
	one, two := waitEffort(t, s.calls), waitEffort(t, s.calls)
	if one.value != "high" || two.value != "max" {
		t.Fatalf("out of order %+v %+v", one, two)
	}
	a.onClaudeFor(c, claude.Message{Type: "effort", RequestID: one.seq, Known: true, Effective: effortPtr("high")})
	if !c.effortPending || *c.effortEffective != "medium" {
		t.Fatal("old acknowledgement won")
	}
	a.onClaudeFor(c, claude.Message{Type: "effort", RequestID: two.seq, Known: true, Effective: effortPtr("low")})
	if c.effortPending || *c.effortEffective != "low" || c.meta.Effort != "max" {
		t.Fatal("actual clamp not reported")
	}
	if label, tip := effortStatus(c); label != "low" || !strings.Contains(tip, "max") {
		t.Fatalf("%s %s", label, tip)
	}
	if c.orch != s || c.generation != 4 || !c.orchWorking || c.orchQueued != 2 || len(c.pending) != 1 || len(c.pending[0].images) != 1 {
		t.Fatal("effort lost active work")
	}
}

func TestEffortErrorsAndOldGenerationCannotPolluteChat(t *testing.T) {
	a := New("")
	c := a.active()
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	s := &effortSession{calls: make(chan effortCall, 2), messages: make(chan claude.Message, 2), err: errors.New("write failed")}
	c.orch, c.generation, c.orchWorking = s, 2, true
	a.setChatEffort(c, "high")
	call := waitEffort(t, s.calls)
	waitCallback(t, posted)
	if c.effortPending || c.effortError == "" || !c.orchWorking {
		t.Fatal("write failure state")
	}
	a.onClaudeFor(c, claude.Message{Type: "error", Scope: "set_effort", RequestID: call.seq, Error: "rejected"})
	if c.effortError != "rejected" || !c.orchWorking || len(c.items) != 0 {
		t.Fatal("scoped error ended turn")
	}
	c.generation = 3
	c.effortKnown, c.effortEffective = true, effortPtr("low")
	s.messages <- claude.Message{Type: "effort", RequestID: call.seq, Known: true, Effective: effortPtr("max")}
	close(s.messages)
	go a.readChatOrchestrator(c, s, 2)
	waitCallback(t, posted)
	waitCallback(t, posted)
	if *c.effortEffective != "low" || c.orch != s {
		t.Fatal("old generation changed state")
	}
}

func TestEffortWritePrecedesFollowingTurn(t *testing.T) {
	for _, pending := range []bool{false, true} {
		a := New("")
		c := a.active()
		gate := make(chan struct{})
		s := &effortSession{calls: make(chan effortCall, 1), gate: gate}
		c.orch = s
		c.generation = 2
		posted := make(chan func(), 8)
		a.post = func(fn func()) { posted <- fn }
		a.setChatEffort(c, "xhigh")
		if pending {
			c.pending = []pendingTurn{{text: "queued input"}}
			a.flushChatPending(c, s, c.generation)
		} else {
			a.send("direct input")
		}
		if !c.sending {
			t.Fatal("turn must remain in flight while effort write is gated")
		}
		close(gate)
		if got := waitEffort(t, s.calls); got.value != "xhigh" {
			t.Fatal(got)
		}
		waitCallback(t, posted)
		if c.sending || len(c.pending) != 0 {
			t.Fatal("following turn did not finish delivery")
		}
	}
}

func TestEffortStartAndResumeUseChatSelection(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	posted := make(chan func(), 2)
	startSidecar = func(_ context.Context, o claude.Options) (claudeSession, error) {
		started <- o
		return nil, errors.New("stub")
	}
	for _, value := range []string{"", "xhigh"} {
		a := New("")
		a.runCtx = context.Background()
		a.post = func(fn func()) { posted <- fn }
		c := a.active()
		c.meta.Effort, c.meta.SessionID = value, "saved-session"
		a.startChatOrchestrator(c)
		o := waitOptions(t, started)
		if o.Effort != value || o.Resume != "saved-session" {
			t.Fatalf("options %+v", o)
		}
		waitCallback(t, posted)
	}
}

func TestComposerEffortMenuKeyboardAndUnknownRoute(t *testing.T) {
	a, c, tt := composerFixture(t)
	c.currentModel = "codex/gpt-6.1-sol[1m]"
	a.draft = "keep draft"
	tt.Frame()
	if err := tt.Click("chat effort"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "effort palette", true)
	for _, value := range effortChoices {
		if _, ok := tt.Find("chat effort " + effortName(value)); !ok {
			t.Fatalf("hidden %s", value)
		}
	}
	before, _ := tt.Find("message")
	menu, _ := tt.Find("effort palette")
	composer, _ := tt.Find("composer")
	if menu.Y+menu.H > composer.Y {
		t.Fatal("effort menu overlaps composer")
	}
	if err := tt.Click("chat effort max"); err != nil {
		t.Fatal(err)
	}
	if c.meta.Effort != "max" || a.draft != "keep draft" {
		t.Fatal("selection lost draft")
	}
	after, _ := tt.Find("message")
	if before != after {
		t.Fatal("menu moved input")
	}
	tt.Click("chat effort")
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if c.meta.Effort != "" || a.draft != "keep draft" {
		t.Fatal("keyboard selection submitted draft")
	}
}
