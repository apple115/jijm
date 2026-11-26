package localstore

import (
	"encoding/json"
	"errors"
	"testing"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localsync"
)

func mustMergeOp(t *testing.T, docID, device string, seq uint64, ms int64, typ string, payload map[string]any) doc.Op {
	t.Helper()
	op, err := doc.NewOp(docID, device, seq, doc.HLC{MS: ms}, typ, payload)
	if err != nil {
		t.Fatalf("build %s op %s/%d: %v", typ, device, seq, err)
	}
	return op
}

func openMergeService(t *testing.T) (*Service, *doc.Workspace) {
	t.Helper()
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	raw, _, err := svc.SyncSnapshot(SyncWorkspaceDoc)
	if err != nil {
		t.Fatalf("local workspace snapshot: %v", err)
	}
	var local doc.Workspace
	if err := json.Unmarshal(raw, &local); err != nil {
		t.Fatalf("decode local workspace snapshot: %v", err)
	}
	return svc, &local
}

func assertMergeVV(t *testing.T, got, want doc.VV) {
	t.Helper()
	for device, seq := range want {
		if got[device] < seq {
			t.Fatalf("merged vv %v does not cover %v", got, want)
		}
	}
}

func TestSyncMergeSnapshotWorkspaceKeepsBothSides(t *testing.T) {
	svc, local := openMergeService(t)
	if err := svc.UpsertProject(core.Project{ID: "pb", Name: "beta", Path: "/tmp/beta", Created: 2}); err != nil {
		t.Fatalf("seed local project: %v", err)
	}
	_, localVV, err := svc.SyncSnapshot(SyncWorkspaceDoc)
	if err != nil {
		t.Fatalf("local vv: %v", err)
	}

	peer := doc.NewWorkspace(local.WorkspaceID, 1)
	op := mustMergeOp(t, SyncWorkspaceDoc, "dev-a", 1, 1000, "project.upsert", map[string]any{
		"id": "pa", "name": "alpha", "path": "/tmp/alpha", "created_at": int64(1),
	})
	if err := peer.Apply(op); err != nil {
		t.Fatalf("apply peer op: %v", err)
	}
	raw, err := json.Marshal(peer.Snapshot())
	if err != nil {
		t.Fatalf("marshal peer workspace snapshot: %v", err)
	}

	mergedVV, err := svc.SyncMergeSnapshot(SyncWorkspaceDoc, raw)
	if err != nil {
		t.Fatalf("merge workspace snapshot: %v", err)
	}
	assertMergeVV(t, mergedVV, localVV.Union(peer.VV))

	mergedRaw, mergedLocalVV, err := svc.SyncSnapshot(SyncWorkspaceDoc)
	if err != nil {
		t.Fatalf("merged workspace snapshot: %v", err)
	}
	var merged doc.Workspace
	if err := json.Unmarshal(mergedRaw, &merged); err != nil {
		t.Fatalf("decode merged workspace snapshot: %v", err)
	}
	if merged.Projects["pa"] == nil {
		t.Fatalf("merged workspace lost the peer project: %v", merged.Projects)
	}
	if merged.Projects["pb"] == nil {
		t.Fatalf("merged workspace lost the local project: %v", merged.Projects)
	}
	assertMergeVV(t, mergedLocalVV, localVV.Union(peer.VV))
}

func TestSyncMergeSnapshotChatKeepsBothSides(t *testing.T) {
	svc, _ := openMergeService(t)
	if err := svc.CreateChatRow(core.Chat{ID: "c1", Title: "chat", Created: 1}); err != nil {
		t.Fatalf("create chat row: %v", err)
	}
	localOp := mustMergeOp(t, "chat-c1", "dev-b", 1, 2000, "item.add", map[string]any{
		"id": "m2", "kind": "user", "author": "me", "created_ms": int64(2000),
	})
	if err := svc.SyncApply("chat-c1", []doc.Op{localOp}); err != nil {
		t.Fatalf("seed local chat op: %v", err)
	}
	_, localVV, err := svc.SyncSnapshot("chat-c1")
	if err != nil {
		t.Fatalf("local chat vv: %v", err)
	}

	peer := doc.NewChatDoc("c1")
	for _, op := range []doc.Op{
		mustMergeOp(t, "chat-c1", "dev-a", 1, 1000, "item.add", map[string]any{
			"id": "m1", "kind": "user", "author": "them", "created_ms": int64(1000),
		}),
		mustMergeOp(t, "chat-c1", "dev-a", 2, 1001, "item.text", map[string]any{
			"id": "m1", "text": "hello",
		}),
	} {
		if err := peer.Apply(op); err != nil {
			t.Fatalf("apply peer chat op: %v", err)
		}
	}
	raw, err := json.Marshal(peer.Snapshot())
	if err != nil {
		t.Fatalf("marshal peer chat snapshot: %v", err)
	}

	mergedVV, err := svc.SyncMergeSnapshot("chat-c1", raw)
	if err != nil {
		t.Fatalf("merge chat snapshot: %v", err)
	}
	assertMergeVV(t, mergedVV, localVV.Union(peer.VV))

	mergedRaw, mergedLocalVV, err := svc.SyncSnapshot("chat-c1")
	if err != nil {
		t.Fatalf("merged chat snapshot: %v", err)
	}
	var merged doc.ChatDoc
	if err := json.Unmarshal(mergedRaw, &merged); err != nil {
		t.Fatalf("decode merged chat snapshot: %v", err)
	}
	if merged.Items["m1"] == nil {
		t.Fatalf("merged chat lost the peer item: %v", merged.Items)
	}
	if merged.Items["m2"] == nil {
		t.Fatalf("merged chat lost the local item: %v", merged.Items)
	}
	if got := merged.Items["m1"].MaterializedText(); got != "hello" {
		t.Fatalf("merged chat text = %q, want %q", got, "hello")
	}
	assertMergeVV(t, mergedLocalVV, localVV.Union(peer.VV))
}

func TestSyncImportSnapshotStillRejectsNonCoveringSnapshot(t *testing.T) {
	svc, local := openMergeService(t)
	if err := svc.UpsertProject(core.Project{ID: "pb", Name: "beta", Path: "/tmp/beta", Created: 2}); err != nil {
		t.Fatalf("seed local project: %v", err)
	}

	peer := doc.NewWorkspace(local.WorkspaceID, 1)
	op := mustMergeOp(t, SyncWorkspaceDoc, "dev-a", 1, 1000, "project.upsert", map[string]any{
		"id": "pa", "name": "alpha", "path": "/tmp/alpha", "created_at": int64(1),
	})
	if err := peer.Apply(op); err != nil {
		t.Fatalf("apply peer op: %v", err)
	}
	raw, err := json.Marshal(peer.Snapshot())
	if err != nil {
		t.Fatalf("marshal peer workspace snapshot: %v", err)
	}

	err = svc.SyncImportSnapshot(SyncWorkspaceDoc, raw)
	if !errors.Is(err, ErrSyncSnapshotStale) {
		t.Fatalf("import non-covering snapshot error = %v, want ErrSyncSnapshotStale", err)
	}
	mergedRaw, _, err := svc.SyncSnapshot(SyncWorkspaceDoc)
	if err != nil {
		t.Fatalf("workspace snapshot after rejected import: %v", err)
	}
	var after doc.Workspace
	if err := json.Unmarshal(mergedRaw, &after); err != nil {
		t.Fatalf("decode workspace snapshot after rejected import: %v", err)
	}
	if after.Projects["pa"] != nil {
		t.Fatalf("rejected import wrote the peer project: %v", after.Projects)
	}
	if after.Projects["pb"] == nil {
		t.Fatalf("rejected import lost the local project: %v", after.Projects)
	}
}

func TestLocalSyncStoreMergesSnapshots(t *testing.T) {
	svc, _ := openMergeService(t)
	var store localsync.SnapshotMerger = NewSyncStore(svc, false)
	if store == nil {
		t.Fatal("sync store does not implement SnapshotMerger")
	}
}
