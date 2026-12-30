package doc

import (
	"encoding/json"
	"testing"
)

func TestWorkspaceProjectEnvCRDTAndCompat(t *testing.T) {
	ws := NewWorkspace("ws-1", 1000)
	op1, err := NewOp("workspace", "dev-a", 1, HLC{MS: 1000}, "project.upsert", map[string]any{
		"id":         "proj-win",
		"host_id":    "0123456789abcdef",
		"env":        "wsl:Ubuntu",
		"name":       "backend",
		"path":       "/home/dev/backend",
		"created_at": int64(1000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Apply(op1); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	proj := ws.Projects["proj-win"]
	if proj == nil {
		t.Fatal("project missing after apply")
	}
	if proj.Env != "wsl:Ubuntu" || proj.Machine != "" {
		t.Fatalf("project = (%q, %q), want env=wsl:Ubuntu machine=''", proj.Env, proj.Machine)
	}

	raw, err := json.Marshal(ws.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var restored Workspace
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Projects["proj-win"].Env != "wsl:Ubuntu" {
		t.Fatalf("restored Env = %q, want wsl:Ubuntu", restored.Projects["proj-win"].Env)
	}

	// Overlay from peer that lacks Env (legacy client) preserves local Env.
	peer := NewWorkspace("ws-1", 1000)
	op2, err := NewOp("workspace", "dev-b", 1, HLC{MS: 2000}, "project.upsert", map[string]any{
		"id":   "proj-win",
		"name": "backend-renamed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.Apply(op2); err != nil {
		t.Fatal(err)
	}
	peer.OverlayLocalState(ws)
	if peer.Projects["proj-win"].Env != "wsl:Ubuntu" {
		t.Fatalf("overlay lost Env: got %q", peer.Projects["proj-win"].Env)
	}
	if peer.Projects["proj-win"].Name != "backend-renamed" {
		t.Fatalf("overlay clobbered newer peer Name: got %q", peer.Projects["proj-win"].Name)
	}
}
