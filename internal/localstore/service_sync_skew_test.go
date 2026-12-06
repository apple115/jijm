package localstore

import (
	"errors"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// TestSyncApplyRejectsFutureClockSkew covers the host's own apply path: an op
// batched more than MaxClockSkew ahead of the host is refused whole, while a
// legitimate clock difference is applied.
func TestSyncApplyRejectsFutureClockSkew(t *testing.T) {
	svc, _ := openMergeService(t)
	now := time.Now()

	future := mustMergeOp(t, SyncWorkspaceDoc, "dev-a", 1,
		now.Add(localsync.MaxClockSkew+time.Minute).UnixMilli(), "project.upsert", map[string]any{
			"id": "p-future", "name": "future", "path": "/future", "created_at": int64(1),
		})
	err := svc.SyncApply(SyncWorkspaceDoc, []doc.Op{future})
	if !errors.Is(err, localsync.ErrClockSkew) {
		t.Fatalf("future batch error = %v, want ErrClockSkew", err)
	}
	if len(svc.ProjectList()) != 0 {
		t.Fatalf("future batch applied projects: %+v", svc.ProjectList())
	}

	near := mustMergeOp(t, SyncWorkspaceDoc, "dev-a", 1,
		now.Add(2*time.Minute).UnixMilli(), "project.upsert", map[string]any{
			"id": "p-near", "name": "near", "path": "/near", "created_at": int64(1),
		})
	if err := svc.SyncApply(SyncWorkspaceDoc, []doc.Op{near}); err != nil {
		t.Fatalf("normal-skew batch: %v", err)
	}
	if len(svc.ProjectList()) != 1 {
		t.Fatalf("normal-skew projects = %+v, want one", svc.ProjectList())
	}
}
