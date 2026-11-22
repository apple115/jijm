package doc

import (
	"encoding/json"
	"testing"
)

func TestWorkspaceTerminalPresetLifecycleAndOverlay(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)

	upsertPayload, _ := json.Marshal(map[string]any{
		"id":            "p-agy",
		"name":          "agy",
		"command":       "agy",
		"host_commands": map[string]string{"linux-box": "/usr/local/bin/agy"},
		"created_at":    int64(1001),
	})
	if err := w.Apply(Op{
		V:       Schema,
		Doc:     "workspace",
		Device:  "mac-1",
		Seq:     1,
		HLC:     HLC{MS: 1001},
		Type:    "terminal_preset.upsert",
		Payload: upsertPayload,
	}); err != nil {
		t.Fatalf("apply upsert: %v", err)
	}

	got := w.TerminalPresets["p-agy"]
	if got == nil {
		t.Fatalf("preset missing after upsert")
	}
	if got.ID != "p-agy" || got.Name != "agy" || got.Command != "agy" {
		t.Fatalf("unexpected preset: %+v", got)
	}
	if got.HostCommands["linux-box"] != "/usr/local/bin/agy" {
		t.Fatalf("unexpected host_commands: %+v", got.HostCommands)
	}

	// Simulate importing a snapshot from an older replica without terminal_presets.
	peer := NewWorkspace("ws-1", 1000)
	peer.OverlayLocalState(w)
	if peer.TerminalPresets["p-agy"] == nil || peer.TerminalPresets["p-agy"].Command != "agy" {
		t.Fatalf("overlay lost local preset: %+v", peer.TerminalPresets)
	}

	// Round-trip JSON decode restores ID and stamps.
	raw, err := json.Marshal(peer.Snapshot())
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded Workspace
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if decoded.TerminalPresets["p-agy"] == nil || decoded.TerminalPresets["p-agy"].ID != "p-agy" {
		t.Fatalf("decoded preset missing id: %+v", decoded.TerminalPresets["p-agy"])
	}

	// Delete marks tombstone and ignores later upserts.
	delPayload, _ := json.Marshal(map[string]any{"id": "p-agy"})
	if err := w.Apply(Op{
		V:       Schema,
		Doc:     "workspace",
		Device:  "mac-1",
		Seq:     2,
		HLC:     HLC{MS: 1002},
		Type:    "terminal_preset.delete",
		Payload: delPayload,
	}); err != nil {
		t.Fatalf("apply delete: %v", err)
	}
	if !w.TerminalPresets["p-agy"].Deleted {
		t.Fatalf("expected preset deleted tombstone")
	}
}
