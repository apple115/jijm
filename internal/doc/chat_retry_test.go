package doc

import "testing"

// TestChatItemRetryAttemptRules pins the item.retry semantics the desktop and
// phone share (spec 7.6/9): the op re-queues the row with the attempt the
// writer chose, an older attempt cannot resurrect a newer one, and a replay of
// the same attempt leaves the row where the host moved it.
func TestChatItemRetryAttemptRules(t *testing.T) {
	c := NewChatDoc("c1")
	apply := func(device string, seq uint64, hlc HLC, typ string, payload any) {
		t.Helper()
		op, err := NewOp("chat-c1", device, seq, hlc, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		if err := c.Apply(op); err != nil {
			t.Fatalf("Apply(%s seq %d): %v", typ, seq, err)
		}
	}

	apply("host", 1, HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "user", "author": "phone", "created_ms": int64(1000),
	})
	apply("host", 2, HLC{MS: 101}, "item.exec", map[string]any{
		"item_id": "i1", "state": "error", "host_id": "host", "attempt": 1, "error": "boom",
	})

	// The person's retry lands in the same millisecond as the failure. The
	// attempt counter, not the wall clock, decides: it becomes queued at 2.
	apply("phone", 1, HLC{MS: 101}, "item.retry", map[string]any{
		"item_id": "i1", "attempt": 2,
	})
	if got := c.Items["i1"].Exec; got == nil || got.State != "queued" || got.Attempt != 2 {
		t.Fatalf("exec after retry = %+v, want queued attempt 2", got)
	}
	if got := c.Items["i1"].Exec.Error; got != "boom" {
		t.Fatalf("retry dropped the failure reason: %q", got)
	}

	// An older attempt (a replayed op from before the retry) is ignored.
	apply("phone", 2, HLC{MS: 200}, "item.retry", map[string]any{
		"item_id": "i1", "attempt": 1,
	})
	if got := c.Items["i1"].Exec; got.Attempt != 2 {
		t.Fatalf("a stale attempt re-queued the row: %+v", got)
	}

	// The same attempt with an older stamp is a replay and changes nothing;
	// a newer stamp for the same attempt is a fresh op and still applies.
	apply("phone", 3, HLC{MS: 90}, "item.retry", map[string]any{
		"item_id": "i1", "attempt": 2,
	})
	if got := c.Items["i1"].Exec; got.Stamp.HLC != (HLC{MS: 101}) {
		t.Fatalf("a replayed retry moved the stamp: %+v", got)
	}
	apply("phone", 4, HLC{MS: 210}, "item.retry", map[string]any{
		"item_id": "i1", "attempt": 2,
	})
	if got := c.Items["i1"].Exec; got.Stamp != (Stamp{HLC: HLC{MS: 210}, Device: "phone"}) {
		t.Fatalf("a fresh retry did not apply: %+v", got)
	}

	// The next attempt supersedes it regardless of the clock.
	apply("phone", 5, HLC{MS: 150}, "item.retry", map[string]any{
		"item_id": "i1", "attempt": 3,
	})
	if got := c.Items["i1"].Exec; got.State != "queued" || got.Attempt != 3 {
		t.Fatalf("exec after attempt 3 = %+v, want queued attempt 3", got)
	}
}
