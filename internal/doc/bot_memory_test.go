package doc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkspaceBotMemoryKeepsNewestValueAndTombstone(t *testing.T) {
	op := func(device string, seq uint64, ms int64, payload map[string]any) Op {
		t.Helper()
		return mustOp(t, "workspace", device, seq, HLC{MS: ms}, "bot.memory", payload)
	}
	w := NewWorkspace("ws", 1)
	for _, item := range []Op{
		op("dev-a", 1, 10, map[string]any{"id": "m1", "data": map[string]string{"body": "v1"}}),
		op("dev-a", 2, 20, map[string]any{"id": "m1", "data": map[string]string{"body": "v2"}}),
		op("dev-b", 1, 15, map[string]any{"id": "m1", "data": map[string]string{"body": "stale"}}),
	} {
		if err := w.Apply(item); err != nil {
			t.Fatal(err)
		}
	}
	got := w.BotMemory["m1"]
	if got == nil || got.Deleted || !strings.Contains(string(got.Data), `"v2"`) || got.Stamp.HLC.MS != 20 {
		t.Fatalf("newest memory value = %+v", got)
	}

	if err := w.Apply(op("dev-a", 3, 30, map[string]any{"id": "m1", "deleted": true})); err != nil {
		t.Fatal(err)
	}
	got = w.BotMemory["m1"]
	if got == nil || !got.Deleted || len(got.Data) != 0 || got.Stamp.HLC.MS != 30 {
		t.Fatalf("deleted memory = %+v", got)
	}
	if err := w.Apply(op("dev-a", 2, 20, map[string]any{"id": "m1", "data": map[string]string{"body": "v2"}})); err != nil {
		t.Fatal(err)
	}
	if w.BotMemory["m1"].Deleted != true {
		t.Fatal("an older write resurrected a deleted memory row")
	}

	raw, err := json.Marshal(w.CloneSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	var decoded Workspace
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.BotMemory["m1"] == nil || !decoded.BotMemory["m1"].Deleted {
		t.Fatalf("snapshot lost the tombstone: %+v", decoded.BotMemory)
	}
}

func TestWorkspaceBotMemoryOverlayKeepsNewerLocalAndPeer(t *testing.T) {
	op := func(device string, seq uint64, ms int64, payload map[string]any) Op {
		t.Helper()
		return mustOp(t, "workspace", device, seq, HLC{MS: ms}, "bot.memory", payload)
	}
	apply := func(ops ...Op) *Workspace {
		t.Helper()
		w := NewWorkspace("ws", 1)
		for _, item := range ops {
			if err := w.Apply(item); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	newer := apply(op("dev-a", 1, 30, map[string]any{"id": "m1", "data": map[string]string{"body": "new"}}))
	older := apply(op("dev-b", 1, 20, map[string]any{"id": "m1", "data": map[string]string{"body": "old"}}))
	older.OverlayLocalState(newer)
	if got := older.BotMemory["m1"]; got == nil || !strings.Contains(string(got.Data), "new") {
		t.Fatalf("peer newer value lost: %+v", got)
	}
	newer.OverlayLocalState(older)
	if got := newer.BotMemory["m1"]; got == nil || !strings.Contains(string(got.Data), "new") {
		t.Fatalf("local newer value lost: %+v", got)
	}

	deleted := apply(op("dev-c", 1, 40, map[string]any{"id": "m1", "deleted": true}))
	deleted.OverlayLocalState(newer)
	if got := deleted.BotMemory["m1"]; got == nil || !got.Deleted {
		t.Fatalf("newer tombstone lost: %+v", got)
	}
	newer.OverlayLocalState(deleted)
	if got := newer.BotMemory["m1"]; got == nil || !got.Deleted {
		t.Fatalf("peer tombstone did not win: %+v", got)
	}
}

func TestWorkspaceBotMemoryRejectsMissingID(t *testing.T) {
	w := NewWorkspace("ws", 1)
	op := mustOp(t, "workspace", "dev-a", 1, HLC{MS: 10}, "bot.memory", map[string]any{"data": "x"})
	if err := w.Apply(op); err == nil {
		t.Fatal("accepted a bot.memory op without an id")
	}
}
