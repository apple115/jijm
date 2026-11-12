package doc

import (
	"errors"
	"strings"
	"testing"
)

// The pending-op caps are tested from inside the package so the byte
// accounting can be checked directly; the public behavior is Apply returning
// ErrPendingFull without losing the ops already buffered.

func TestWorkspacePendingOpsCapsCount(t *testing.T) {
	w := NewWorkspace("ws", 0)
	// Withhold seq 1 and push every later sequence: all of them are buffered.
	for seq := uint64(2); seq <= maxPendingOps+1; seq++ {
		op := mustOp(t, "workspace", "dev-b", seq, HLC{MS: int64(seq)}, "host.upsert", map[string]any{
			"id": "h1", "name": "host",
		})
		if err := w.Apply(op); err != nil {
			t.Fatalf("gap op %d: %v", seq, err)
		}
	}
	if got := len(w.PendingOps()); got != maxPendingOps {
		t.Fatalf("buffered ops = %d, want %d", got, maxPendingOps)
	}

	// One op past the cap is rejected and not buffered.
	overflow := mustOp(t, "workspace", "dev-b", uint64(maxPendingOps+2), HLC{MS: 1}, "host.upsert", map[string]any{
		"id": "h1", "name": "overflow",
	})
	if err := w.Apply(overflow); !errors.Is(err, ErrPendingFull) {
		t.Fatalf("op over cap = %v, want ErrPendingFull", err)
	}
	if got := len(w.PendingOps()); got != maxPendingOps {
		t.Fatalf("buffered ops after rejection = %d, want %d", got, maxPendingOps)
	}
	if got := w.VV["dev-b"]; got != 0 {
		t.Fatalf("vv after rejection = %d, want 0", got)
	}

	// Filling the missing gap still applies every buffered op.
	first := mustOp(t, "workspace", "dev-b", 1, HLC{MS: 1}, "host.upsert", map[string]any{
		"id": "h1", "name": "first",
	})
	if err := w.Apply(first); err != nil {
		t.Fatalf("fill gap: %v", err)
	}
	if got := len(w.PendingOps()); got != 0 {
		t.Fatalf("buffered ops after gap fill = %d, want 0", got)
	}
	if got := w.VV["dev-b"]; got != maxPendingOps+1 {
		t.Fatalf("vv after gap fill = %d, want %d", got, maxPendingOps+1)
	}
}

func TestWorkspacePendingOpsCapsBytes(t *testing.T) {
	w := NewWorkspace("ws", 0)
	text := strings.Repeat("x", 1<<20) // ~1 MiB per payload
	// Enough ~1 MiB payloads to pass the byte cap; the loop stays bounded even
	// if the cap regresses so a broken build cannot allocate without limit.
	attempts := maxPendingBytes/(1<<20) + 4
	var accepted uint64
	rejected := false
	for seq := uint64(2); seq <= uint64(attempts)+1; seq++ {
		op := mustOp(t, "workspace", "dev-b", seq, HLC{MS: int64(seq)}, "chat.upsert", map[string]any{
			"id": "c1", "title": text,
		})
		err := w.Apply(op)
		if err != nil {
			if !errors.Is(err, ErrPendingFull) {
				t.Fatalf("op %d = %v, want ErrPendingFull", seq, err)
			}
			rejected = true
			break
		}
		accepted++
	}
	if !rejected {
		t.Fatalf("buffered %d ops (~%d MiB) without hitting the byte cap", accepted, accepted)
	}
	if accepted == 0 {
		t.Fatal("no ops were buffered before the byte cap")
	}
	if got := len(w.PendingOps()); got != int(accepted) {
		t.Fatalf("buffered ops = %d, want %d", got, accepted)
	}
	if got := w.pending.bufferedBytes(); got > maxPendingBytes {
		t.Fatalf("buffered bytes = %d, over the %d cap", got, maxPendingBytes)
	}
	if got := w.VV["dev-b"]; got != 0 {
		t.Fatalf("vv after rejection = %d, want 0", got)
	}

	// Filling the missing gap still applies every buffered op.
	first := mustOp(t, "workspace", "dev-b", 1, HLC{MS: 1}, "chat.upsert", map[string]any{"id": "c1"})
	if err := w.Apply(first); err != nil {
		t.Fatalf("fill gap: %v", err)
	}
	if got := len(w.PendingOps()); got != 0 {
		t.Fatalf("buffered ops after gap fill = %d, want 0", got)
	}
	if got := w.VV["dev-b"]; got != accepted+1 {
		t.Fatalf("vv after gap fill = %d, want %d", got, accepted+1)
	}
}
