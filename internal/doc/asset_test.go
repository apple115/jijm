package doc

import (
	"encoding/json"
	"testing"
)

func TestWorkspaceAssetLifecycleAndOverlay(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)

	upsertPayload, _ := json.Marshal(map[string]any{
		"id":         "a1b2c3d4",
		"kind":       "web",
		"title":      "lark",
		"url":        "https://www.larksuite.com",
		"project_id": "proj-1",
		"chat_id":    "chat-1",
		"created_at": int64(1700000001),
	})
	if err := w.Apply(Op{
		V:       Schema,
		Doc:     "workspace",
		Device:  "mac-1",
		Seq:     1,
		HLC:     HLC{MS: 1001},
		Type:    "asset.upsert",
		Payload: upsertPayload,
	}); err != nil {
		t.Fatalf("apply asset.upsert: %v", err)
	}

	got := w.Assets["a1b2c3d4"]
	if got == nil {
		t.Fatalf("asset missing after upsert")
	}
	if got.ID != "a1b2c3d4" || got.Kind != "web" || got.Title != "lark" || got.URL != "https://www.larksuite.com" || got.ChatID != "chat-1" {
		t.Fatalf("unexpected asset: %+v", got)
	}

	// Promote to project (clear chat_id) from mobile device at newer HLC.
	promotePayload, _ := json.Marshal(map[string]any{
		"id":         "a1b2c3d4",
		"project_id": "proj-1",
		"chat_id":    "",
		"title":      "Lark Docs",
	})
	if err := w.Apply(Op{
		V:       Schema,
		Doc:     "workspace",
		Device:  "ios-1",
		Seq:     1,
		HLC:     HLC{MS: 2000},
		Type:    "asset.upsert",
		Payload: promotePayload,
	}); err != nil {
		t.Fatalf("apply promote: %v", err)
	}
	if got.ChatID != "" || got.Title != "Lark Docs" || got.ProjectID != "proj-1" {
		t.Fatalf("promote did not take effect: %+v", got)
	}

	peer := NewWorkspace("ws-1", 1000)
	peer.OverlayLocalState(w)
	if peer.Assets["a1b2c3d4"] == nil || peer.Assets["a1b2c3d4"].URL != "https://www.larksuite.com" {
		t.Fatalf("overlay lost asset: %+v", peer.Assets)
	}

	raw, err := json.Marshal(peer.Snapshot())
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded Workspace
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if decoded.Assets["a1b2c3d4"] == nil || decoded.Assets["a1b2c3d4"].ID != "a1b2c3d4" {
		t.Fatalf("decoded asset missing id: %+v", decoded.Assets["a1b2c3d4"])
	}

	delPayload, _ := json.Marshal(map[string]any{"id": "a1b2c3d4"})
	if err := w.Apply(Op{
		V:       Schema,
		Doc:     "workspace",
		Device:  "mac-1",
		Seq:     2,
		HLC:     HLC{MS: 3000},
		Type:    "asset.delete",
		Payload: delPayload,
	}); err != nil {
		t.Fatalf("apply asset.delete: %v", err)
	}
	if !w.Assets["a1b2c3d4"].Deleted {
		t.Fatalf("expected asset deleted tombstone")
	}
}
