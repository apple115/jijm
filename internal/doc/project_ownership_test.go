package doc

import (
	"encoding/json"
	"testing"
)

func TestWorkspaceProjectOwnership(t *testing.T) {
	older := mustOp(t, "workspace", "a", 1, HLC{MS: 10}, "project.upsert", map[string]any{
		"id": "project", "owner": map[string]string{"bot_id": "bot-a", "home_id": "home-a"},
	})
	newer := mustOp(t, "workspace", "b", 1, HLC{MS: 20}, "project.upsert", map[string]any{
		"id": "project", "owner": map[string]string{"bot_id": "bot-b"},
	})
	rename := mustOp(t, "workspace", "c", 1, HLC{MS: 30}, "project.upsert", map[string]any{
		"id": "project", "name": "renamed", "bot_home": true, "path": "",
	})
	clear := mustOp(t, "workspace", "b", 2, HLC{MS: 40}, "project.upsert", map[string]any{
		"id": "project", "owner": map[string]string{},
	})
	apply := func(ops ...Op) *Workspace {
		t.Helper()
		w := NewWorkspace("ws", 1)
		for _, op := range ops {
			if err := w.Apply(op); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	readSnapshot := func(w *Workspace) *Workspace {
		t.Helper()
		raw, err := json.Marshal(w.CloneSnapshot())
		if err != nil {
			t.Fatal(err)
		}
		var decoded Workspace
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		return &decoded
	}
	check := func(w *Workspace, wantOwner string, wantMS int64) {
		t.Helper()
		row := w.Projects["project"]
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["owner"]) != wantOwner || row.Fields["owner"].HLC.MS != wantMS {
			t.Errorf("owner = %s, stamps = %+v, want owner %s at %d", fields["owner"], row.Fields, wantOwner, wantMS)
		}
		if row.Name != "renamed" || row.Path != "" || string(fields["bot_home"]) != "true" {
			t.Errorf("unexpected project row: %s", raw)
		}
	}
	for _, ops := range [][]Op{{older, newer, rename}, {rename, newer, older}} {
		check(readSnapshot(apply(ops...)), `{"bot_id":"bot-b"}`, 20)
	}

	assigned := readSnapshot(apply(older, rename))
	updated := readSnapshot(apply(newer))
	updated.OverlayLocalState(assigned)
	check(updated, `{"bot_id":"bot-b"}`, 20)
	cleared := readSnapshot(apply(rename, newer, clear, older))
	check(cleared, `{}`, 40)
	cleared.OverlayLocalState(updated)
	check(cleared, `{}`, 40)
	updated.OverlayLocalState(cleared)
	check(updated, `{}`, 40)
}
