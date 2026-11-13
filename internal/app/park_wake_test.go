package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/hc"
)

// parkWakeSession is the fake sidecar a wake turn must reach. Turn records
// each delivered text and signals on calls without blocking the sender.
type parkWakeSession struct {
	mu    sync.Mutex
	turns []string
	calls chan string
}

func newParkWakeSession() *parkWakeSession {
	return &parkWakeSession{calls: make(chan string, 8)}
}

func (s *parkWakeSession) Turn(_ context.Context, text string, _ ...claude.Image) error {
	s.mu.Lock()
	s.turns = append(s.turns, text)
	s.mu.Unlock()
	s.calls <- text
	return nil
}

func (s *parkWakeSession) Interrupt(context.Context) error { return nil }
func (s *parkWakeSession) SetModel(string, int) error      { return nil }
func (s *parkWakeSession) Close() error                    { return nil }
func (s *parkWakeSession) Events() <-chan claude.Message   { return nil }

func (s *parkWakeSession) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.turns)
}

// parkWakeHarness is one active chat with a live fake sidecar.
func parkWakeHarness(t *testing.T) (*App, *chatState, *parkWakeSession) {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.runCtx = context.Background()
	c := newChatState("parked chat", "")
	a.chats = []*chatState{c}
	a.loadActiveMirror(c)
	s := newParkWakeSession()
	c.orch = s
	return a, c, s
}

func parkLabels(chatID string) map[string]string {
	return map[string]string{"jijm.wait": "1", "jijm.chat": chatID}
}

// workerLabels mark an agent worker: jijm.kind alone is enough to wake the
// chat it belongs to, with no jijm.wait.
func workerLabels(chatID string) map[string]string {
	return map[string]string{"jijm.kind": "claude", "jijm.chat": chatID}
}

func parkedTerminal(address, state string, turn uint64, labels map[string]string) hc.Terminal {
	return hc.Terminal{Address: address, State: state, Turn: turn, Labels: labels}
}

func requireParkWake(t *testing.T, s *parkWakeSession) string {
	t.Helper()
	select {
	case text := <-s.calls:
		return text
	case <-time.After(2 * time.Second):
		t.Fatal("the wait terminal finished but no turn reached the sidecar")
		return ""
	}
}

func requireNoParkWake(t *testing.T, s *parkWakeSession) {
	t.Helper()
	select {
	case text := <-s.calls:
		t.Fatalf("an unexpected wake turn reached the sidecar: %q", text)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestParkWakeIgnoresTerminalsWithoutAWakeLabel: a terminal needs either
// jijm.wait=1 or jijm.kind, and either way a jijm.chat id to wake.
func TestParkWakeIgnoresTerminalsWithoutAWakeLabel(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
	}{
		{"no labels", nil},
		{"wait disabled", map[string]string{"jijm.wait": "0", "jijm.chat": "abcdef01"}},
		{"wait without chat", map[string]string{"jijm.wait": "1"}},
		{"chat without wait", map[string]string{"jijm.chat": "abcdef01"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			a, _, s := parkWakeHarness(t)
			a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
				parkedTerminal("t7", "live", 3, tt.labels),
			}})
			a.applyEvent(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
			requireNoParkWake(t, s)
		})
	}
}

// TestParkWakeFinishedWakesTheLabelledChatOnce: a finished wait injects
// one self-contained event turn into the labelled chat, and no repeat,
// old or later event delivers a second one.
func TestParkWakeFinishedWakesTheLabelledChatOnce(t *testing.T) {
	a, _, activeSession := parkWakeHarness(t)
	background := newChatState("background", "")
	backgroundSession := newParkWakeSession()
	background.orch = backgroundSession
	a.chats = append(a.chats, background)

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t7", "live", 3, parkLabels(background.meta.ID)),
	}})
	a.applyEvent(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})

	text := requireParkWake(t, backgroundSession)
	for _, want := range []string{"t7", "finished", "hc read t7"} {
		if !strings.Contains(text, want) {
			t.Fatalf("wake turn lacks %q: %q", want, text)
		}
	}
	if !strings.HasPrefix(text, "[event]") {
		t.Fatalf("wake turn is not marked as an event: %q", text)
	}
	if got := backgroundSession.count(); got != 1 {
		t.Fatalf("wake delivered %d turns, want exactly 1", got)
	}
	// The active chat was not the labelled one.
	requireNoParkWake(t, activeSession)

	// A duplicate with a newer sequence is still the same (address, turn,
	// state) and must not wake again.
	a.applyEvent(hc.Event{Seq: 3, Type: "finished", Terminal: "t7"})
	requireNoParkWake(t, backgroundSession)

	// An old event is dropped by the sequence guard.
	a.applyEvent(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
	requireNoParkWake(t, backgroundSession)
}

// TestParkWakeLostWakesWithTheStateInTheText: a lost wait is a wake too,
// and the event says which state the address is in.
func TestParkWakeLostWakesWithTheStateInTheText(t *testing.T) {
	a, c, s := parkWakeHarness(t)
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("box/t9", "live", 4, parkLabels(c.meta.ID)),
	}})
	a.applyEvent(hc.Event{Seq: 2, Type: "lost", Terminal: "box/t9"})

	text := requireParkWake(t, s)
	for _, want := range []string{"box/t9", "lost", "hc read box/t9"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lost wake lacks %q: %q", want, text)
		}
	}
}

// TestParkWakeTurnEndWakesTheLabelledChatOnce: a worker parked by label
// wakes its chat at a turn end, and neither the same turn again nor a
// status event wakes a second time.
func TestParkWakeTurnEndWakesTheLabelledChatOnce(t *testing.T) {
	a, _, activeSession := parkWakeHarness(t)
	worker := newChatState("worker chat", "")
	workerSession := newParkWakeSession()
	worker.orch = workerSession
	a.chats = append(a.chats, worker)

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t8", "live", 1, parkLabels(worker.meta.ID)),
	}})
	done := hc.Event{Seq: 2, Type: "turn", Terminal: "t8",
		Data: json.RawMessage(`{"state":"done","turn":2}`)}
	a.applyEvent(done)

	text := requireParkWake(t, workerSession)
	for _, want := range []string{"t8", "turn 2", "done", "hc read t8"} {
		if !strings.Contains(text, want) {
			t.Fatalf("turn wake lacks %q: %q", want, text)
		}
	}
	if got := workerSession.count(); got != 1 {
		t.Fatalf("turn wake delivered %d turns, want exactly 1", got)
	}
	// The active chat was not the labelled one.
	requireNoParkWake(t, activeSession)

	// The same turn again is the same wake, even with a newer sequence.
	done.Seq = 3
	a.applyEvent(done)
	requireNoParkWake(t, workerSession)

	// A status event reporting done is not a turn end.
	a.applyEvent(hc.Event{Seq: 4, Type: "status", Terminal: "t8",
		Data: json.RawMessage(`{"state":"done"}`)})
	requireNoParkWake(t, workerSession)
}

// TestParkWakeWorkerTurnEndWakesWithoutTheWaitLabel: jijm.kind marks an
// agent worker, so its jijm.chat label is its wake target even without
// jijm.wait=1. The same turn again and a status event do not wake twice.
func TestParkWakeWorkerTurnEndWakesWithoutTheWaitLabel(t *testing.T) {
	a, c, s := parkWakeHarness(t)
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t16z", "live", 1, workerLabels(c.meta.ID)),
	}})
	done := hc.Event{Seq: 2, Type: "turn", Terminal: "t16z",
		Data: json.RawMessage(`{"state":"done","turn":2}`)}
	a.applyEvent(done)

	text := requireParkWake(t, s)
	for _, want := range []string{"t16z", "turn 2", "done", "hc read t16z"} {
		if !strings.Contains(text, want) {
			t.Fatalf("worker turn wake lacks %q: %q", want, text)
		}
	}
	if got := s.count(); got != 1 {
		t.Fatalf("worker turn wake delivered %d turns, want exactly 1", got)
	}

	// The same turn again is the same wake, even with a newer sequence.
	done.Seq = 3
	a.applyEvent(done)
	requireNoParkWake(t, s)

	// A status event reporting done is not a turn end.
	a.applyEvent(hc.Event{Seq: 4, Type: "status", Terminal: "t16z",
		Data: json.RawMessage(`{"state":"done"}`)})
	requireNoParkWake(t, s)
}

// TestParkWakeWorkerFinishedAndLostWake: a worker that finishes or is lost
// wakes its chat, and the event names the address.
func TestParkWakeWorkerFinishedAndLostWake(t *testing.T) {
	for _, state := range []string{"finished", "lost"} {
		t.Run(state, func(t *testing.T) {
			a, c, s := parkWakeHarness(t)
			a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
				parkedTerminal("box/t16z", "live", 2, workerLabels(c.meta.ID)),
			}})
			a.applyEvent(hc.Event{Seq: 2, Type: state, Terminal: "box/t16z"})

			text := requireParkWake(t, s)
			for _, want := range []string{"box/t16z", state, "hc read box/t16z"} {
				if !strings.Contains(text, want) {
					t.Fatalf("worker %s wake lacks %q: %q", state, want, text)
				}
			}
		})
	}
}

// TestParkWakeNeedsAKindOrWaitAndAChat: jijm.chat alone opts a terminal in
// to neither wake kind, and a worker without a chat has no wake target.
func TestParkWakeNeedsAKindOrWaitAndAChat(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
	}{
		{"chat only", map[string]string{"jijm.chat": "abcdef01"}},
		{"kind without chat", map[string]string{"jijm.kind": "claude"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			a, _, s := parkWakeHarness(t)
			a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
				parkedTerminal("t16z", "live", 3, tt.labels),
			}})
			a.applyEvent(hc.Event{Seq: 2, Type: "finished", Terminal: "t16z"})
			requireNoParkWake(t, s)
		})
	}
}

// TestParkWakeSnapshotSeedsTheCurrentWorkerTurn: a kind and chat worker
// already at turn 2 when the app connects is baseline, so a replayed turn
// 2 is ignored and the next turn wakes.
func TestParkWakeSnapshotSeedsTheCurrentWorkerTurn(t *testing.T) {
	a, c, s := parkWakeHarness(t)
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t16z", "live", 2, workerLabels(c.meta.ID)),
	}})

	a.applyEvent(hc.Event{Seq: 2, Type: "turn", Terminal: "t16z",
		Data: json.RawMessage(`{"state":"done","turn":2}`)})
	requireNoParkWake(t, s)

	a.applyEvent(hc.Event{Seq: 3, Type: "turn", Terminal: "t16z",
		Data: json.RawMessage(`{"state":"done","turn":3}`)})
	text := requireParkWake(t, s)
	for _, want := range []string{"turn 3", "done", "hc read t16z"} {
		if !strings.Contains(text, want) {
			t.Fatalf("worker turn wake lacks %q: %q", want, text)
		}
	}
}

// TestParkWakeSnapshotSeedsTheCurrentTurn: a worker already at turn 2 when
// the app connects does not wake for turn 2 again, but a later turn does.
func TestParkWakeSnapshotSeedsTheCurrentTurn(t *testing.T) {
	a, c, s := parkWakeHarness(t)
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t8", "live", 2, parkLabels(c.meta.ID)),
	}})

	a.applyEvent(hc.Event{Seq: 2, Type: "turn", Terminal: "t8",
		Data: json.RawMessage(`{"state":"done","turn":2}`)})
	requireNoParkWake(t, s)

	a.applyEvent(hc.Event{Seq: 3, Type: "turn", Terminal: "t8",
		Data: json.RawMessage(`{"state":"done","turn":3}`)})
	text := requireParkWake(t, s)
	for _, want := range []string{"turn 3", "done", "hc read t8"} {
		if !strings.Contains(text, want) {
			t.Fatalf("turn wake lacks %q: %q", want, text)
		}
	}
}

// TestParkWakeStartupSnapshotIsBaselineOnly: a wait that was already over
// when the app connected is not replayed, including when its finished
// event arrives again later.
func TestParkWakeStartupSnapshotIsBaselineOnly(t *testing.T) {
	a, c, s := parkWakeHarness(t)
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t7", "finished", 3, parkLabels(c.meta.ID)),
	}})
	requireNoParkWake(t, s)

	// A later event for the baseline terminal is not news.
	a.applyEvent(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
	requireNoParkWake(t, s)
}

// TestParkWakeDropsAWakeForADeletedChat: the labelled chat no longer
// exists, so its wait has nowhere to wake.
func TestParkWakeDropsAWakeForADeletedChat(t *testing.T) {
	a, _, activeSession := parkWakeHarness(t)
	deleted := newChatState("deleted", "")
	deletedSession := newParkWakeSession()
	deleted.orch = deletedSession
	a.chats = append(a.chats, deleted)
	a.deleteChat(deleted.meta.ID)

	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		parkedTerminal("t7", "live", 3, parkLabels(deleted.meta.ID)),
	}})
	a.applyEvent(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})

	requireNoParkWake(t, deletedSession)
	requireNoParkWake(t, activeSession)
	if got := a.chatByID(deleted.meta.ID); got != nil {
		t.Fatalf("the deleted chat came back: %+v", got.meta)
	}
}
