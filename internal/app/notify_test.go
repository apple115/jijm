package app

import "testing"

func TestRevealRunSwitchesToItsChatAndOpensTheCard(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	second := newChatState("chat 2", "")
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.chatsLoaded = true
	a.loadActiveMirror(first)
	a.runs = []Run{{
		ID: "run2", Terminal: "t8", ChatID: second.meta.ID,
		Status: "done", Turn: 1,
	}}

	a.revealRun("run2")

	if a.activeChatID != second.meta.ID {
		t.Fatalf("active chat %q, want %q", a.activeChatID, second.meta.ID)
	}
	if a.selectedRun != "run2" {
		t.Fatalf("selected run %q", a.selectedRun)
	}
	if !a.cardOpen("run2") {
		t.Fatal("the run's card stayed closed")
	}
	if a.pendingReveal != "" {
		t.Fatalf("reveal was left pending: %q", a.pendingReveal)
	}
}

func TestRevealRunRemembersAClickBeforeWindowAndRun(t *testing.T) {
	a := New("")

	// A cold-start notification click has no window yet.
	a.RevealRun("run1")
	if a.pendingReveal != "run1" {
		t.Fatalf("pending reveal %q", a.pendingReveal)
	}
	if a.selectedRun != "" {
		t.Fatalf("applied without a window: %q", a.selectedRun)
	}

	// The run's snapshot arrives; applying the remembered click opens it.
	a.runs = []Run{{ID: "run1", Terminal: "t1", Status: "done", Turn: 1}}
	a.applyPendingReveal()
	if a.pendingReveal != "" {
		t.Fatalf("the reveal stayed pending: %q", a.pendingReveal)
	}
	if a.selectedRun != "run1" || !a.cardOpen("run1") {
		t.Fatalf("selected %q card open %v", a.selectedRun, a.cardOpen("run1"))
	}

	// A run that still is not there stays remembered for a later refresh.
	a.pendingReveal = "missing"
	a.applyPendingReveal()
	if a.pendingReveal != "missing" {
		t.Fatal("a missing run must keep the click pending")
	}
}
