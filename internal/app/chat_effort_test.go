package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"jijm/internal/claude"
)

func effortPtr(v string) *string { return &v }

// A new chat starts at the default effort; Inherit is a choice, not the
// starting point.
func TestNewChatStartsAtDefaultEffort(t *testing.T) {
	waitSettings()
	settingsFile(t)
	a := New("")
	c := a.active()
	if c.meta.Effort != defaultEffort {
		t.Fatalf("new chat effort = %q", c.meta.Effort)
	}
	if label, _ := effortStatus(c); label != defaultEffort {
		t.Fatalf("effort chip = %q", label)
	}
}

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
	if _, err := SaveChats(context.Background(), store, a.ChatMetas(), 0, nil); err != nil {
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

func TestEffortBusyDefersRestartToTurnEnd(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	startSidecar = func(_ context.Context, o claude.Options) (engineSession, error) {
		started <- o
		return &fakeOrch{}, nil
	}
	a := New("")
	a.runCtx = context.Background()
	c := a.active()
	s := &fakeOrch{}
	c.meta.SessionID = "sess-effort"
	c.orch, c.generation, c.orchWorking = s, 4, true
	c.orchEffort = "medium"

	a.setChatEffort(c, "max")
	if c.orch != s || c.generation != 4 || !c.orchWorking {
		t.Fatal("effort change interrupted busy chat")
	}
	if _, tip := effortStatus(c); !strings.Contains(tip, "applied after the current turn") {
		t.Fatalf("busy effort tip = %q", tip)
	}

	a.onClaudeFor(c, claude.Message{Type: "turn_end", Subtype: "success"})
	opts := waitOptions(t, started)
	if opts.Effort != "max" || opts.Resume != "sess-effort" {
		t.Fatalf("deferred effort restart = %+v", opts)
	}
}

func TestEffortStartAndResumeUseChatSelection(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 2)
	posted := make(chan func(), 2)
	startSidecar = func(_ context.Context, o claude.Options) (engineSession, error) {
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
