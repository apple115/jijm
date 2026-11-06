package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/hc"
)

func workspaceHarness(t *testing.T) *terminalHarness {
	h := newTerminalHarness(t)
	a := h.app
	a.inspector.tab = inspectorTerminal
	a.runs = []Run{
		{ID: "a", Terminal: "t1", ChatID: a.activeChatID, State: "live"},
		{ID: "b", Terminal: "t2", ChatID: a.activeChatID, State: "live"},
		{ID: "c", Terminal: "t3", ChatID: a.activeChatID, State: "live"},
		{ID: "other", Terminal: "t4", ChatID: "another-chat", State: "live"},
	}
	a.selectedRun = "a"
	a.syncTerminalPanel()
	h.waitFor("primary", func() bool { return a.terminal.phase == terminalLive })
	a.setTerminalWorkspaceWide(true)
	return h
}

func TestTerminalWorkspacePairSwitchShrinkAndClose(t *testing.T) {
	h := workspaceHarness(t)
	a := h.app
	a.chooseTerminalCompanion(a.runs[1])
	h.waitFor("pair", func() bool { return a.terminalWorkspace.second.phase == terminalLive })
	first, second := h.connAt(0), h.connAt(1)
	a.chooseTerminalCompanion(a.runs[2])
	h.waitFor("replacement", func() bool {
		return a.terminalWorkspace.second.phase == terminalLive && a.terminalWorkspace.second.runID == "c"
	})
	if !second.isClosed() || first.isClosed() {
		t.Fatal("replacement closed wrong connection")
	}
	third := h.connAt(2)
	a.setTerminalWorkspaceWide(false)
	if !third.isClosed() || first.isClosed() {
		t.Fatal("narrow mode did not retain only primary")
	}
	a.setTerminalWorkspaceWide(true)
	h.waitFor("reopen pair", func() bool { return a.terminalWorkspace.second.phase == terminalLive })
	a.selectInspectorTab(inspectorBrowser)
	if !first.isClosed() || !h.connAt(3).isClosed() {
		t.Fatal("hidden tab retained connections")
	}
	if len(a.runs) != 4 {
		t.Fatal("closing views changed workers")
	}
}

func TestTerminalWorkspacePairSurvivesMissingPrimary(t *testing.T) {
	h := workspaceHarness(t)
	a := h.app
	a.chooseTerminalCompanion(a.runs[1])
	h.waitFor("pair", func() bool { return a.terminalWorkspace.second.phase == terminalLive })
	pair := h.connAt(1)
	a.selectedRun = "missing"
	a.syncTerminalPanel()
	a.syncTerminalPanel()
	if a.terminal.phase != terminalIdle || a.terminalWorkspace.second.phase != terminalLive || pair.isClosed() {
		t.Fatal("missing primary repeatedly detached the valid companion")
	}
}

func TestTerminalWorkspaceScopeAndDuplicateAddress(t *testing.T) {
	h := workspaceHarness(t)
	a := h.app
	a.chooseTerminalCompanion(a.runs[1])
	h.waitFor("pair", func() bool { return a.terminalWorkspace.second.phase == terminalLive })
	pair := h.connAt(1)
	a.selectRun("b")
	h.waitFor("selected pair", func() bool { return a.terminal.phase == terminalLive && a.terminal.runID == "b" })
	if !pair.isClosed() || a.terminalWorkspace.secondID != "" {
		t.Fatal("same address retained twice")
	}
	a.chooseTerminalCompanion(a.runs[2])
	h.waitFor("new pair", func() bool { return a.terminalWorkspace.second.phase == terminalLive })
	other := newChatState("Other", "")
	a.chats = append(a.chats, other)
	a.activeChatID = other.meta.ID
	a.syncTerminalPanel()
	if a.terminal.phase != terminalIdle || a.terminalWorkspace.second.phase != terminalIdle || a.terminalWorkspace.secondID != "" {
		t.Fatal("old chat streams survived scope change")
	}
}

func TestTerminalWorkspaceLatePairAndRetryAreDiscarded(t *testing.T) {
	h := workspaceHarness(t)
	a := h.app
	gate := make(chan struct{})
	h.mu.Lock()
	h.gate = gate
	h.mu.Unlock()
	a.chooseTerminalCompanion(a.runs[1])
	h.waitCalls(2)
	a.closeTerminalPane(&a.terminalWorkspace.second)
	close(gate)
	h.waitFor("late close", func() bool { return h.connAt(1) != nil && h.connAt(1).isClosed() })
	if a.terminalWorkspace.second.phase != terminalIdle {
		t.Fatal("late pair installed")
	}
	h.mu.Lock()
	h.gate = nil
	h.mu.Unlock()
	a.chooseTerminalCompanion(a.runs[2])
	h.waitFor("pair again", func() bool { return a.terminalWorkspace.second.phase == terminalLive })
	h.connAt(2).end(errors.New("transport lost"))
	h.waitFor("retry", func() bool { return a.terminalWorkspace.second.phase == terminalRetrying })
	st := &a.terminalWorkspace.second
	gen, id, address := st.gen, st.runID, st.address
	a.closeTerminalPane(st)
	a.terminalRetryFiredFor(st, gen, id, address)
	if st.phase != terminalIdle || st.retryTimer != nil {
		t.Fatal("closed pane retried")
	}
}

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

func TestTerminalWorkspaceLayoutAndCloseButton(t *testing.T) {
	h := workspaceHarness(t)
	a := h.app
	a.inspector.width = 700
	a.chooseTerminalCompanion(a.runs[1])
	h.waitFor("pair", func() bool { return a.terminalWorkspace.second.phase == terminalLive })
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	primary, _ := tt.Find("primary terminal pane")
	secondary, ok := tt.Find("secondary terminal pane")
	if !ok || primary.H < 150 || secondary.H < 150 || primary.Y+primary.H > secondary.Y {
		t.Fatalf("primary=%+v secondary=%+v", primary, secondary)
	}
	if _, ok := tt.Find("select terminal other"); ok {
		t.Fatal("unrelated chat worker exposed")
	}
	if err := tt.Click("close secondary terminal"); err != nil {
		t.Fatal(err)
	}
	if !h.connAt(1).isClosed() || h.connAt(0).isClosed() {
		t.Fatal("close button affected wrong pane")
	}
}
