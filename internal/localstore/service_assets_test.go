package localstore

import (
	"testing"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func TestServiceAssetsSyncRoundTrip(t *testing.T) {
	mac, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("open mac store: %v", err)
	}
	defer mac.Close()

	phone, err := OpenReplica(t.TempDir())
	if err != nil {
		t.Fatalf("open phone store: %v", err)
	}
	defer phone.Close()

	// Join phone replica to mac's workspace and seed via snapshot.
	if err := phone.AdoptWorkspace(mac.WorkspaceID()); err != nil {
		t.Fatalf("phone adopt workspace: %v", err)
	}
	snap, _, err := mac.SyncSnapshot(SyncWorkspaceDoc)
	if err != nil {
		t.Fatalf("mac snapshot: %v", err)
	}
	if err := phone.SyncImportSnapshot(SyncWorkspaceDoc, snap); err != nil {
		t.Fatalf("phone import snapshot: %v", err)
	}

	asset := core.Asset{
		ID:        core.NewAssetID(),
		Kind:      core.AssetKindWeb,
		Title:     "Dev Preview",
		URL:       "http://localhost:3000",
		ProjectID: "proj-1",
		ChatID:    "chat-1",
	}
	if err := mac.UpsertAsset(asset); err != nil {
		t.Fatalf("mac UpsertAsset: %v", err)
	}

	// Sync mac -> phone.
	_, phoneVV, _ := phone.SyncSnapshot(SyncWorkspaceDoc)
	ops, complete, err := mac.SyncOpsSince(SyncWorkspaceDoc, phoneVV)
	if err != nil || !complete || len(ops) == 0 {
		t.Fatalf("mac SyncOpsSince: ops=%d complete=%v err=%v", len(ops), complete, err)
	}
	if err := phone.SyncApply(SyncWorkspaceDoc, ops); err != nil {
		t.Fatalf("phone SyncApply: %v", err)
	}

	gotPhone := phone.Assets()
	if len(gotPhone) != 1 || gotPhone[0].ID != asset.ID || gotPhone[0].URL != "http://localhost:3000" || gotPhone[0].ChatID != "chat-1" {
		t.Fatalf("phone Assets = %+v", gotPhone)
	}

	// Promote on phone (clear ChatID) and update URL -> sync phone -> mac.
	promoted := gotPhone[0]
	promoted.ChatID = ""
	promoted.URL = "http://localhost:3000/dashboard"
	promoted.Title = "Dashboard"
	if err := phone.UpsertAsset(promoted); err != nil {
		t.Fatalf("phone UpsertAsset promote: %v", err)
	}

	_, macVV, _ := mac.SyncSnapshot(SyncWorkspaceDoc)
	backOps, complete, err := phone.SyncOpsSince(SyncWorkspaceDoc, macVV)
	if err != nil || !complete || len(backOps) == 0 {
		t.Fatalf("phone SyncOpsSince: ops=%d complete=%v err=%v", len(backOps), complete, err)
	}
	if err := mac.SyncApply(SyncWorkspaceDoc, backOps); err != nil {
		t.Fatalf("mac SyncApply: %v", err)
	}

	gotMac := mac.Assets()
	if len(gotMac) != 1 || gotMac[0].ChatID != "" || gotMac[0].URL != "http://localhost:3000/dashboard" || gotMac[0].Title != "Dashboard" {
		t.Fatalf("mac Assets after promote = %+v", gotMac)
	}

	// Delete on mac -> sync mac -> phone.
	if err := mac.DeleteAsset(asset.ID); err != nil {
		t.Fatalf("mac DeleteAsset: %v", err)
	}
	_, phoneVV2, _ := phone.SyncSnapshot(SyncWorkspaceDoc)
	delOps, complete, err := mac.SyncOpsSince(SyncWorkspaceDoc, phoneVV2)
	if err != nil || !complete || len(delOps) == 0 {
		t.Fatalf("mac SyncOpsSince delete: ops=%d complete=%v err=%v", len(delOps), complete, err)
	}
	if err := phone.SyncApply(SyncWorkspaceDoc, delOps); err != nil {
		t.Fatalf("phone SyncApply delete: %v", err)
	}
	if rem := phone.Assets(); len(rem) != 0 {
		t.Fatalf("phone Assets after delete = %+v, want empty", rem)
	}
	_ = doc.VV{}
}
