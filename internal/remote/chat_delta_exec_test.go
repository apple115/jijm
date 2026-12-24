package remote

import "testing"

func TestBuildChatDeltaCarriesExecOnlyChanges(t *testing.T) {
	tests := []struct {
		name   string
		before ChatItem
		after  ChatItem
	}{
		{
			name:   "state running to interrupted",
			before: ChatItem{ID: "row-1", Kind: "assistant", Text: "working", ExecState: "running", ExecAttempt: 1},
			after:  ChatItem{ID: "row-1", Kind: "assistant", Text: "working", ExecState: "interrupted", ExecAttempt: 1},
		},
		{
			name:   "dispatched input leaves the queue",
			before: ChatItem{ID: "row-1", Kind: "user", Text: "follow-up", ExecState: "queued"},
			after:  ChatItem{ID: "row-1", Kind: "user", Text: "follow-up"},
		},
		{
			name:   "attempt bump on retry",
			before: ChatItem{ID: "row-1", Kind: "user", Text: "again", ExecState: "error", ExecAttempt: 1},
			after:  ChatItem{ID: "row-1", Kind: "user", Text: "again", ExecState: "error", ExecAttempt: 2},
		},
		{
			name:   "error text arrives",
			before: ChatItem{ID: "row-1", Kind: "user", Text: "oops", ExecState: "error"},
			after:  ChatItem{ID: "row-1", Kind: "user", Text: "oops", ExecState: "error", ExecError: "host exited"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prev := deviceChatSeen{
				version: 4,
				items:   []ChatItem{tc.before},
			}
			chat := ChatSnapshot{Version: 5, Items: []ChatItem{tc.after}}

			delta := buildChatDelta("chat-1", prev, chat)

			if delta.Reset {
				t.Fatalf("an exec-only change must not reset the thread")
			}
			if len(delta.Upsert) != 1 {
				t.Fatalf("upsert = %d items, want exactly the changed row: %+v", len(delta.Upsert), delta.Upsert)
			}
			got := delta.Upsert[0]
			if got.ID != tc.after.ID {
				t.Fatalf("upsert id = %q, want %q", got.ID, tc.after.ID)
			}
			if got.ExecState != tc.after.ExecState {
				t.Errorf("upsert exec_state = %q, want %q", got.ExecState, tc.after.ExecState)
			}
			if got.ExecAttempt != tc.after.ExecAttempt {
				t.Errorf("upsert exec_attempt = %d, want %d", got.ExecAttempt, tc.after.ExecAttempt)
			}
			if got.ExecError != tc.after.ExecError {
				t.Errorf("upsert exec_error = %q, want %q", got.ExecError, tc.after.ExecError)
			}
			if len(delta.Remove) != 0 {
				t.Errorf("remove = %v, want none", delta.Remove)
			}
		})
	}
}

func TestBuildChatDeltaSkipsUnchangedRows(t *testing.T) {
	row := ChatItem{ID: "row-1", Kind: "user", Text: "same", ExecState: "done", ExecAttempt: 1}
	prev := deviceChatSeen{
		version: 4,
		items:   []ChatItem{row},
	}
	chat := ChatSnapshot{Version: 5, Items: []ChatItem{row}}

	delta := buildChatDelta("chat-1", prev, chat)

	if len(delta.Upsert) != 0 || len(delta.Remove) != 0 || delta.Reset {
		t.Fatalf("unchanged rows must not be resent: %+v", delta)
	}
}

func TestBuildChatDeltaCarriesObservedCheckout(t *testing.T) {
	prev := deviceChatSeen{
		version:          4,
		items:            []ChatItem{{ID: "row-1", Kind: "assistant", Text: "done"}},
		observedRepo:     "/repo",
		observedWorktree: "",
		observedRev:      1,
	}
	chat := ChatSnapshot{
		Version:          5,
		Items:            []ChatItem{{ID: "row-1", Kind: "assistant", Text: "done"}},
		ObservedRepo:     "/repo",
		ObservedWorktree: "/repo/.worktrees/feat",
		ObservedRev:      2,
	}
	delta := buildChatDelta("chat-1", prev, chat)
	if delta.ObservedRepo != "/repo" || delta.ObservedWorktree != "/repo/.worktrees/feat" || delta.ObservedRev != 2 {
		t.Fatalf("delta observed = (%q, %q, %d), want the feat worktree at rev 2", delta.ObservedRepo, delta.ObservedWorktree, delta.ObservedRev)
	}
}
