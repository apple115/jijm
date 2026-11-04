package hc

import (
	"encoding/json"
	"testing"
)

func testState() State {
	return StateFrom(1, []Terminal{
		{
			Address: "t7",
			State:   "live",
			Turn:    1,
			Title:   "fix-auth",
			Labels: map[string]string{
				"jijm.run":  "0123456789abcdef",
				"jijm.kind": "claude",
			},
			Status:   &Status{State: "working"},
			Reported: true,
		},
		{
			Address:  "box/t8",
			State:    "live",
			Title:    "review",
			Labels:   map[string]string{"jijm.run": "fedcba9876543210"},
			Reported: false,
		},
	})
}

func TestStatusEventReplacesStatus(t *testing.T) {
	s := testState().Apply(Event{
		Seq:      2,
		Type:     "status",
		Terminal: "t7",
		Data:     json.RawMessage(`{"status":{"state":"blocked","kind":"permission"},"reported":true}`),
	})
	t7 := s.Terminals["t7"]
	if t7.Status == nil || t7.Status.State != "blocked" || t7.Status.Kind != "permission" {
		t.Fatalf("status %+v", t7.Status)
	}
	if s.Seq != 2 {
		t.Fatalf("seq %d", s.Seq)
	}
}

func TestStatusEventDirectShape(t *testing.T) {
	s := testState().Apply(Event{
		Type:     "status",
		Terminal: "t7",
		Data:     json.RawMessage(`{"state":"done"}`),
	})
	if got := s.Terminals["t7"].Status.State; got != "done" {
		t.Fatalf("state %q", got)
	}
}

func TestTurnAndTitleEvents(t *testing.T) {
	s := testState().
		Apply(Event{Type: "turn", Terminal: "t7", Data: json.RawMessage(`{"turn": 3}`)}).
		Apply(Event{Type: "title", Terminal: "t7", Data: json.RawMessage(`{"title":"fix-auth v2"}`)})
	t7 := s.Terminals["t7"]
	if t7.Turn != 3 || t7.Title != "fix-auth v2" {
		t.Fatalf("turn=%d title=%q", t7.Turn, t7.Title)
	}
}

func TestLabelsEventReplacesLabels(t *testing.T) {
	s := testState().Apply(Event{
		Type:     "labels",
		Terminal: "t7",
		Data:     json.RawMessage(`{"labels":{"jijm.run":"aaaa","jijm.kind":"codex"}}`),
	})
	labels := s.Terminals["t7"].Labels
	if labels["jijm.run"] != "aaaa" || labels["jijm.kind"] != "codex" || len(labels) != 2 {
		t.Fatalf("labels %+v", labels)
	}
}

func TestCreatedAndRemovedEvents(t *testing.T) {
	s := testState().Apply(Event{
		Type: "created",
		Data: json.RawMessage(`{"address":"t9","state":"live","labels":{"jijm.run":"cccc"}}`),
	})
	if _, ok := s.Terminals["t9"]; !ok {
		t.Fatalf("t9 missing: %+v", s.Terminals)
	}
	s = s.Apply(Event{Type: "removed", Terminal: "t9"})
	if _, ok := s.Terminals["t9"]; ok {
		t.Fatalf("t9 still there")
	}
}

func TestFinishedAndLostEvents(t *testing.T) {
	s := testState().
		Apply(Event{Type: "finished", Terminal: "t7", Data: json.RawMessage(`{"exit_code":0}`)}).
		Apply(Event{Type: "lost", Terminal: "box/t8", Data: json.RawMessage(`{"reason":"program exited"}`)})
	if got := s.Terminals["t7"].State; got != "finished" {
		t.Fatalf("t7 state %q", got)
	}
	if s.Terminals["t7"].ExitCode == nil || *s.Terminals["t7"].ExitCode != 0 {
		t.Fatalf("exit code %+v", s.Terminals["t7"].ExitCode)
	}
	lost := s.Terminals["box/t8"]
	if lost.State != "lost" || lost.Reason == nil || *lost.Reason != "program exited" {
		t.Fatalf("lost %+v", lost)
	}
}

func TestApplyDoesNotMutateOriginal(t *testing.T) {
	s := testState()
	_ = s.Apply(Event{
		Type:     "status",
		Terminal: "t7",
		Data:     json.RawMessage(`{"status":{"state":"done"}}`),
	})
	if s.Terminals["t7"].Status.State != "working" {
		t.Fatalf("original status changed: %+v", s.Terminals["t7"].Status)
	}
}

func TestUnknownEventIsNoOp(t *testing.T) {
	s := testState()
	got := s.Apply(Event{Type: "something-new", Terminal: "t7"})
	if got.Terminals["t7"].Status.State != "working" {
		t.Fatalf("state changed: %+v", got.Terminals["t7"])
	}
}

func TestEventForUnknownTerminalIsIgnored(t *testing.T) {
	s := testState()
	got := s.Apply(Event{Type: "status", Terminal: "t99", Data: json.RawMessage(`{"state":"done"}`)})
	if len(got.Terminals) != 2 {
		t.Fatalf("terminals %+v", got.Terminals)
	}
}

func TestReplaceRebuildsFromMissedTerminals(t *testing.T) {
	s := testState().Replace(9, []Terminal{{Address: "t9", State: "live"}})
	if s.Seq != 9 || len(s.Terminals) != 1 || s.Terminals["t9"].State != "live" {
		t.Fatalf("state %+v", s)
	}
}
