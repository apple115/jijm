package app

import (
	"context"
	"testing"
	"time"

	"jijm/internal/hc"
)

// TestReadLaterQueuesOneFollowUpWhileBusy is the done-output bug: the done
// state requests a history read while the working state's screen read is
// still in flight. The request must survive as one follow-up read.
func TestReadLaterQueuesOneFollowUpWhileBusy(t *testing.T) {
	old := readTerminal
	t.Cleanup(func() { readTerminal = old })
	calls := make(chan int, 4)
	readTerminal = func(_ *hc.Client, _ context.Context, _ string, lines int) (hc.ReadResult, error) {
		calls <- lines
		return hc.ReadResult{Text: "fresh"}, nil
	}

	a := New("")
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	a.hc = &hc.Client{}
	a.reading["t7"] = true // an earlier screen read is still in flight
	a.outputs["t7"] = &TerminalOutput{}
	a.runs = []Run{{ID: "run1", Terminal: "t7", Turn: 2, Status: "done"}}
	a.selectedRun = "run1"
	open := true
	a.openCards["run1"] = &open

	a.syncOutput()
	if got := a.readAgain["t7"]; got != historyLines {
		t.Fatalf("queued follow-up asks for %d lines, want %d", got, historyLines)
	}
	if n := len(calls); n != 0 {
		t.Fatalf("a read started while one was in flight: %d", n)
	}

	// The screen read finishes; its follow-up asks for history.
	a.finishRead("t7", hc.ReadResult{Text: "stale"}, nil)
	select {
	case lines := <-calls:
		if lines != historyLines {
			t.Fatalf("follow-up read %d lines, want %d", lines, historyLines)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the follow-up read never started")
	}

	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the follow-up result never reached the UI")
	}
	if out := a.outputs["t7"]; out.Text != "fresh" {
		t.Fatalf("output %q, want fresh", out.Text)
	}
	if _, ok := a.readAgain["t7"]; ok {
		t.Fatal("the follow-up repeated")
	}
	select {
	case n := <-calls:
		t.Fatalf("an extra read started with %d lines", n)
	case <-time.After(50 * time.Millisecond):
	}
}
