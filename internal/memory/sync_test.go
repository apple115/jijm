package memory

import (
	"encoding/json"
	"testing"
)

func TestStoreSinkAndApplyRow(t *testing.T) {
	type captured struct {
		id      string
		data    []byte
		deleted bool
	}
	var rows []captured
	src, err := OpenWorkspace(t.TempDir(), func(id string, data []byte, deleted bool) error {
		rows = append(rows, captured{id: id, data: append([]byte(nil), data...), deleted: deleted})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := src.WriteEntry(Entry{
		Scope: ScopeBot, ProjectID: "home", BotID: "b1",
		Kind: KindNote, Body: "prefer compact tables", Source: "test", Confidence: ConfidenceExplicit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].deleted || rows[0].id != entry.ID || !json.Valid(rows[0].data) {
		t.Fatalf("entry sink rows = %+v", rows)
	}

	dst, err := OpenWorkspace(t.TempDir(), func(string, []byte, bool) error { t.Fatal("re-emitted received mutation"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := dst.ApplyRow(rows[0].id, rows[0].data, false); err != nil {
		t.Fatal(err)
	}
	got, err := dst.Current(ScopeBot, "home", "b1")
	if err != nil || len(got) != 1 || got[0].Body != "prefer compact tables" {
		t.Fatalf("applied entry = %+v, %v", got, err)
	}

	if err := src.DeleteWithReason(entry.ID, "cleanup"); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !rows[1].deleted || rows[1].id != entry.ID {
		t.Fatalf("delete sink rows = %+v", rows)
	}
	if err := dst.ApplyRow(rows[1].id, rows[1].data, true); err != nil {
		t.Fatal(err)
	}
	got, err = dst.Current(ScopeBot, "home", "b1")
	if err != nil || len(got) != 0 {
		t.Fatalf("deleted entry still current: %+v, %v", got, err)
	}
	if tombstoned, _ := dst.IsTombstoned(entry.ID); !tombstoned {
		t.Fatal("synced deletion left no tombstone")
	}

	goal, err := src.SaveGoal(Goal{
		ProjectID: "home", BotID: "b1", Title: "Ship sync", Status: GoalActive, Source: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[2].deleted || rows[2].id != goal.ID {
		t.Fatalf("goal sink rows = %+v", rows)
	}
	if err := dst.ApplyRow(rows[2].id, rows[2].data, false); err != nil {
		t.Fatal(err)
	}
	goals, err := dst.Goals("home", "b1")
	if err != nil || len(goals) != 1 || goals[0].Title != "Ship sync" {
		t.Fatalf("applied goal = %+v, %v", goals, err)
	}
	if err := src.DeleteGoal("home", "b1", goal.ID); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || !rows[3].deleted || rows[3].id != goal.ID {
		t.Fatalf("goal delete sink rows = %+v", rows)
	}
	if err := dst.ApplyRow(rows[3].id, rows[3].data, true); err != nil {
		t.Fatal(err)
	}
	if goals, _ := dst.Goals("home", "b1"); len(goals) != 0 {
		t.Fatalf("deleted goal still present: %+v", goals)
	}
	if tombstoned, _ := dst.IsTombstoned(goal.ID); !tombstoned {
		t.Fatal("synced goal deletion left no tombstone")
	}
}
