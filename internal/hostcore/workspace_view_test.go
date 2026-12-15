package hostcore

import "testing"

// TestWorkspaceSnapshotReportsOwnTurnRunning checks the stop signal clients
// read: while the host executes the chat's own turn, turn_running is true;
// worker activity alone never sets it. Both projections the host can serve are
// checked — ListState loads every chat, SummaryListState is the compact one the
// headless host's snapshot uses, and a field missing from either reads as a
// stopped turn on every client.
func TestWorkspaceSnapshotReportsOwnTurnRunning(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111111")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		for _, states := range [][]ChatListState{r.ListState(), r.SummaryListState()} {
			snap := WorkspaceSnapshot(1, nil, nil, states)
			if len(snap.Chats) != 1 || snap.Chats[0].TurnRunning == nil || *snap.Chats[0].TurnRunning {
				t.Fatalf("idle chat turn_running = %+v", snap.Chats)
			}
		}
	})

	// Start the sidecar with one finished turn, then hold the next one open.
	loop.do(t, func() {
		if err := r.Send(meta.ID, "warm up", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "warm-up reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to warm up")
	})

	fake := (*fakes)[0]
	fake.mu.Lock()
	fake.hold = true
	fake.mu.Unlock()
	loop.do(t, func() {
		if err := r.Send(meta.ID, "hold it", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "turn running", func() bool {
		for _, state := range r.ListState() {
			if state.Meta.ID == meta.ID {
				return state.TurnRunning
			}
		}
		return false
	})
	loop.do(t, func() {
		for _, states := range [][]ChatListState{r.ListState(), r.SummaryListState()} {
			snap := WorkspaceSnapshot(2, nil, nil, states)
			if len(snap.Chats) != 1 || snap.Chats[0].TurnRunning == nil || !*snap.Chats[0].TurnRunning {
				t.Fatalf("running chat turn_running = %+v", snap.Chats)
			}
		}
	})

	fake.release()
	waitRuntime(t, loop, "turn finished", func() bool {
		for _, state := range r.ListState() {
			if state.Meta.ID == meta.ID {
				return !state.Working && !state.TurnRunning
			}
		}
		return false
	})
}
