package hostcore

import (
	"encoding/json"
	"testing"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/memory"
)

func TestSeedBotMemoryMovesPreferencesToTheHome(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	root := t.TempDir()
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	pref, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeBot, ProjectID: "p1", BotID: "b1",
		Kind: memory.KindNote, Body: "prefer compact tables", Source: "test", Confidence: memory.ConfidenceExplicit,
	})
	if err != nil {
		t.Fatal(err)
	}
	home := core.Project{ID: "h1", Name: "Lead", BotHome: true, Bots: []core.Bot{{ID: "b1", ProjectID: "h1", Name: "Lead"}}}
	if err := docs.UpsertProject(home); err != nil {
		t.Fatal(err)
	}
	seeded, err := SeedBotMemory(docs, root)
	if err != nil {
		t.Fatal(err)
	}
	if seeded != 1 {
		t.Fatalf("seeded %d entries", seeded)
	}
	row, ok := docs.BotMemoryRows()[pref.ID]
	if !ok || row.Deleted || len(row.Data) == 0 {
		t.Fatalf("seeded row = %+v", row)
	}
	var decoded memory.Row
	if err := json.Unmarshal(row.Data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Type != "entry" || decoded.Scope != memory.ScopeBot || decoded.ProjectID != "h1" ||
		decoded.BotID != "b1" || decoded.Entry == nil || decoded.Entry.Body != "prefer compact tables" {
		t.Fatalf("seeded row data = %+v", decoded)
	}
	again, err := SeedBotMemory(docs, root)
	if err != nil || again != 0 {
		t.Fatalf("second seed = %d, %v", again, err)
	}
}

func TestOpenSyncedMemoryMaterializesAndDeletesRows(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	entry := memory.Entry{
		ID: "m-synced", Scope: memory.ScopeBot, ProjectID: "h1", BotID: "b1",
		Kind: memory.KindNote, Body: "shared preference", Source: "test", Confidence: memory.ConfidenceExplicit,
	}
	live, err := json.Marshal(memory.Row{
		Type: "entry", Scope: entry.Scope, ProjectID: entry.ProjectID, BotID: entry.BotID, Entry: &entry,
	})
	if err != nil {
		t.Fatal(err)
	}
	current, err := docs.CompareAndSetBotMemory(entry.ID, live, false, doc.Stamp{})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()

	store, err := OpenSyncedMemory(docs, root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Current(memory.ScopeBot, "h1", "b1")
	if err != nil || len(got) != 1 || got[0].Body != "shared preference" {
		t.Fatalf("materialized = %+v, %v", got, err)
	}

	tomb, err := json.Marshal(memory.Row{
		Type: "entry", Scope: entry.Scope, ProjectID: entry.ProjectID, BotID: entry.BotID, Entry: &entry,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docs.CompareAndSetBotMemory(entry.ID, tomb, true, current.Stamp); err != nil {
		t.Fatal(err)
	}
	store, err = OpenSyncedMemory(docs, root)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := store.Current(memory.ScopeBot, "h1", "b1"); len(got) != 0 {
		t.Fatalf("deleted row still current: %+v", got)
	}
	if tombstones, _ := store.IsTombstoned(entry.ID); !tombstones {
		t.Fatal("synced deletion left no tombstone")
	}
}
