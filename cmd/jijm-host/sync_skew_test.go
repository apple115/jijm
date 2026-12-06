package main

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"jijm/internal/diag"
	"jijm/internal/doc"
	"jijm/internal/localsync"
	"jijm/internal/remote"
)

var _ remote.SyncPolicyBackend = (*hostRuntime)(nil)

// TestHostRuntimeCountsClockSkewRejections covers the metric: a sync batch
// whose op is beyond the skew bound is refused with the typed error and the
// dedicated counter moves.
func TestHostRuntimeCountsClockSkewRejections(t *testing.T) {
	tempHostPaths(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt, _, err := startHostRuntime(ctx, io.Discard)
	if err != nil {
		t.Fatalf("startHostRuntime: %v", err)
	}
	defer rt.stop()

	op, err := doc.NewOp("workspace", "dev-skew", 1,
		doc.HLC{MS: time.Now().Add(localsync.MaxClockSkew + time.Minute).UnixMilli()},
		"project.upsert", map[string]any{
			"id": "p1", "name": "skewed", "path": "/skewed", "created_at": int64(1),
		})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "workspace", Ops: []doc.Op{op}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Sync("dev-skew", []localsync.Message{msg}); !errors.Is(err, localsync.ErrClockSkew) {
		t.Fatalf("sync error = %v, want ErrClockSkew", err)
	}
	if got := rt.counters.Snapshot()[diag.CounterSyncClockSkew]; got != 1 {
		t.Fatalf("clock skew counter = %d, want 1", got)
	}
}
