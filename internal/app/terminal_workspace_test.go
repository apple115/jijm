package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/hc"
)

func TestTerminalWorkspaceBoundsConcurrentAttach(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	var active, peak atomic.Int32
	gate := make(chan struct{})
	done := make(chan struct{}, 2)
	a.terminal.post = func(func()) {}
	a.terminal.attach = func(context.Context, string, hc.AttachOptions) (terminalConn, error) {
		n := active.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		<-gate
		active.Add(-1)
		done <- struct{}{}
		return nil, context.Canceled
	}
	for i := 0; i < 2; i++ {
		a.startTerminal(Run{ID: "a", Terminal: "t1"})
		deadline := time.Now().Add(time.Second)
		for active.Load() < int32(i+1) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}
	for i := 0; i < 20; i++ {
		a.startTerminal(Run{ID: "a", Terminal: "t1"})
	}
	a.stopTerminal()
	close(gate)
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("attach blocked")
		}
	}
	if peak.Load() != 2 {
		t.Fatalf("peak attach calls=%d", peak.Load())
	}
}

func TestTerminalFollowsTheChatNotTheProject(t *testing.T) {
	h := newTerminalHarness(t)
	a := h.app
	first := newChatState("first", "p1")
	second := newChatState("second", "p1")
	a.chats = []*chatState{first, second}
	a.chatsLoaded = true
	a.activeChatID = first.meta.ID
	a.runs = []Run{
		{ID: "mine", Terminal: "t1", ChatID: first.meta.ID, Project: "p1", State: "live"},
		{ID: "foreign", Terminal: "t2", ChatID: second.meta.ID, Project: "p1", State: "live"},
	}
	// A global selection left on the other chat's run must not move the tab.
	a.selectedRun = "foreign"
	a.inspector.tab = inspectorTerminal

	runs := a.terminalWorkspaceRuns()
	if len(runs) != 1 || runs[0].ID != "mine" {
		t.Fatalf("first chat runs=%+v, want only mine", runs)
	}

	a.syncTerminalPanel()
	h.waitFor("first chat terminal", func() bool { return a.terminal.phase == terminalLive })
	if a.terminal.runID != "mine" || a.terminal.address != "t1" {
		t.Fatalf("attached %q/%q, want mine/t1", a.terminal.runID, a.terminal.address)
	}
	firstConn := h.connAt(0)

	a.activeChatID = second.meta.ID
	a.syncTerminalPanel()
	h.waitFor("second chat terminal", func() bool {
		return a.terminal.phase == terminalLive && a.terminal.runID == "foreign"
	})
	if a.terminal.address != "t2" {
		t.Fatalf("attached %q, want t2", a.terminal.address)
	}
	if !firstConn.isClosed() {
		t.Fatal("old chat's stream stayed open after the chat switch")
	}
}
