package main

import (
	"encoding/json"
	"strings"
	"testing"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

type parkWakeSent struct {
	chatID string
	text   string
}

type parkWakeHarness struct {
	w        *parkWakeTracker
	state    hc.State
	sent     []parkWakeSent
	attempts int
	failed   map[string]bool
}

func newParkWakeHarness() *parkWakeHarness {
	h := &parkWakeHarness{failed: make(map[string]bool)}
	h.w = newParkWakeTracker(func(chatID, text string) error {
		h.attempts++
		if h.failed[chatID] {
			return remote.ErrUnknownChat
		}
		h.sent = append(h.sent, parkWakeSent{chatID: chatID, text: text})
		return nil
	}, nil)
	return h
}

func (h *parkWakeHarness) snapshot(seq uint64, terminals ...hc.Terminal) {
	h.state = hc.StateFrom(seq, terminals)
	h.w.Seed(h.state)
}

func (h *parkWakeHarness) event(ev hc.Event) {
	if ev.Seq <= h.state.Seq {
		return
	}
	before := h.state
	h.state = before.Apply(ev)
	h.w.OnEvent(before, ev)
}

func parkWakeLabels(chatID string) map[string]string {
	return map[string]string{"jijm.wait": "1", "jijm.chat": chatID}
}

func parkWakeWorkerLabels(chatID string) map[string]string {
	return map[string]string{"jijm.kind": "claude", "jijm.chat": chatID}
}

func parkWakeTerminal(address, state string, turn uint64, labels map[string]string) hc.Terminal {
	return hc.Terminal{Address: address, State: state, Turn: turn, Labels: labels}
}

func requireParkWake(t *testing.T, h *parkWakeHarness, wantChat string) parkWakeSent {
	t.Helper()
	if len(h.sent) != 1 {
		t.Fatalf("wake sends = %d (%+v), want exactly 1 to %s", len(h.sent), h.sent, wantChat)
	}
	s := h.sent[0]
	if s.chatID != wantChat {
		t.Fatalf("wake went to chat %q, want %q", s.chatID, wantChat)
	}
	return s
}

func requireNoParkWake(t *testing.T, h *parkWakeHarness) {
	t.Helper()
	if len(h.sent) != 0 {
		t.Fatalf("unexpected wake sends: %+v", h.sent)
	}
}

func requireWakeText(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("wake turn lacks %q: %q", want, text)
		}
	}
}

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
			h := newParkWakeHarness()
			h.snapshot(1, parkWakeTerminal("t7", "live", 3, tt.labels))
			h.event(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
			requireNoParkWake(t, h)
		})
	}
}

func TestParkWakeFinishedWakesTheLabelledChatOnce(t *testing.T) {
	h := newParkWakeHarness()
	name := "watch-a"
	term := parkWakeTerminal("t7", "live", 3, parkWakeLabels("chat-b"))
	term.Name = &name
	h.snapshot(1, term)
	h.event(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})

	s := requireParkWake(t, h, "chat-b")
	requireWakeText(t, s.text, "t7", "finished", "Name: watch-a.", "hc read t7")
	if !strings.HasPrefix(s.text, "[event] parked wait ") {
		t.Fatalf("wake turn is not marked as an event: %q", s.text)
	}

	h.event(hc.Event{Seq: 3, Type: "finished", Terminal: "t7"})
	if len(h.sent) != 1 {
		t.Fatalf("duplicate finished delivered %d wakes, want 1", len(h.sent))
	}

	h.event(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
	if len(h.sent) != 1 {
		t.Fatalf("old finished delivered %d wakes, want 1", len(h.sent))
	}
}

func TestParkWakeLostWakesWithTheStateInTheText(t *testing.T) {
	h := newParkWakeHarness()
	h.snapshot(1, parkWakeTerminal("box/t9", "live", 4, parkWakeLabels("abcdef01")))
	h.event(hc.Event{Seq: 2, Type: "lost", Terminal: "box/t9"})

	s := requireParkWake(t, h, "abcdef01")
	requireWakeText(t, s.text, "box/t9", "lost", "hc read box/t9")
}

func TestParkWakeTurnEndWakesTheLabelledChatOnce(t *testing.T) {
	for _, tt := range []struct {
		name   string
		labels map[string]string
	}{
		{"wait label", parkWakeLabels("abcdef01")},
		{"worker kind", parkWakeWorkerLabels("abcdef01")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newParkWakeHarness()
			h.snapshot(1, parkWakeTerminal("t8", "live", 1, tt.labels))
			done := hc.Event{Seq: 2, Type: "turn", Terminal: "t8",
				Data: json.RawMessage(`{"state":"done","turn":2}`)}
			h.event(done)

			s := requireParkWake(t, h, "abcdef01")
			requireWakeText(t, s.text, "t8", "turn 2", "done", "hc read t8")

			done.Seq = 3
			h.event(done)
			if len(h.sent) != 1 {
				t.Fatalf("same turn again delivered %d wakes, want 1", len(h.sent))
			}

			h.event(hc.Event{Seq: 4, Type: "status", Terminal: "t8",
				Data: json.RawMessage(`{"state":"done"}`)})
			if len(h.sent) != 1 {
				t.Fatalf("status event delivered %d wakes, want 1", len(h.sent))
			}
		})
	}
}

func TestParkWakeWorkerFinishedAndLostWake(t *testing.T) {
	for _, state := range []string{"finished", "lost"} {
		t.Run(state, func(t *testing.T) {
			h := newParkWakeHarness()
			h.snapshot(1, parkWakeTerminal("box/t16z", "live", 2, parkWakeWorkerLabels("abcdef01")))
			h.event(hc.Event{Seq: 2, Type: state, Terminal: "box/t16z"})

			s := requireParkWake(t, h, "abcdef01")
			requireWakeText(t, s.text, "box/t16z", state, "hc read box/t16z")
		})
	}
}

func TestParkWakeSnapshotSeedsTheCurrentTurn(t *testing.T) {
	h := newParkWakeHarness()
	h.snapshot(1, parkWakeTerminal("t8", "live", 2, parkWakeWorkerLabels("abcdef01")))

	h.event(hc.Event{Seq: 2, Type: "turn", Terminal: "t8",
		Data: json.RawMessage(`{"state":"done","turn":2}`)})
	requireNoParkWake(t, h)

	h.event(hc.Event{Seq: 3, Type: "turn", Terminal: "t8",
		Data: json.RawMessage(`{"state":"done","turn":3}`)})
	s := requireParkWake(t, h, "abcdef01")
	requireWakeText(t, s.text, "turn 3", "done", "hc read t8")
}

func TestParkWakeStartupSnapshotIsBaselineOnly(t *testing.T) {
	h := newParkWakeHarness()
	h.snapshot(1, parkWakeTerminal("t7", "finished", 3, parkWakeLabels("abcdef01")))
	requireNoParkWake(t, h)

	h.event(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
	requireNoParkWake(t, h)
}

func TestParkWakeDropsAWakeForADeletedChat(t *testing.T) {
	h := newParkWakeHarness()
	h.failed["deadbeef"] = true
	h.snapshot(1, parkWakeTerminal("t7", "live", 3, parkWakeLabels("deadbeef")))
	h.event(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
	h.event(hc.Event{Seq: 3, Type: "finished", Terminal: "t7"})

	requireNoParkWake(t, h)
	if h.attempts != 1 {
		t.Fatalf("send attempts = %d, want 1 (no retry)", h.attempts)
	}
}

func TestParkWakeAddressReuseWakesAgain(t *testing.T) {
	h := newParkWakeHarness()
	h.snapshot(1, parkWakeTerminal("t7", "live", 3, parkWakeLabels("abcdef01")))
	h.event(hc.Event{Seq: 2, Type: "finished", Terminal: "t7"})
	requireParkWake(t, h, "abcdef01")

	h.event(hc.Event{Seq: 3, Type: "created", Terminal: "t7",
		Data: json.RawMessage(`{"address":"t7","state":"live","turn":0,"labels":{"jijm.wait":"1","jijm.chat":"abcdef01"}}`)})
	h.event(hc.Event{Seq: 4, Type: "finished", Terminal: "t7"})
	if len(h.sent) != 2 {
		t.Fatalf("wakes after address reuse = %d, want 2", len(h.sent))
	}
}
