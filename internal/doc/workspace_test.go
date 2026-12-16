package doc

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestWorkspaceAutoTitleOp checks the eligibility flag's workspace
// round trip: an explicit value applies, an upsert that omits it leaves the
// row alone, an explicit false is a real write, and the snapshot JSON keeps
// the field.
func TestWorkspaceAutoTitleOp(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	apply := func(seq uint64, payload map[string]any) {
		t.Helper()
		op, err := NewOp("workspace", "a", seq, HLC{MS: 100 + int64(seq)}, "chat.upsert", payload)
		if err != nil {
			t.Fatalf("NewOp(seq %d): %v", seq, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(seq %d): %v", seq, err)
		}
	}

	apply(1, map[string]any{"id": "c1", "title": "chat 1", "auto_title": true})
	if chat := w.Chats["c1"]; chat == nil || !chat.AutoTitle {
		t.Fatalf("chat after create %+v", chat)
	}
	// A later upsert that does not mention the field must not clear it.
	apply(2, map[string]any{"id": "c1", "title": "renamed"})
	if !w.Chats["c1"].AutoTitle {
		t.Fatal("a title-only upsert cleared auto_title")
	}
	raw, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"auto_title":true`) {
		t.Fatalf("snapshot lost auto_title: %s", raw)
	}
	// The pointer payload makes an explicit false a real write too.
	apply(3, map[string]any{"id": "c1", "auto_title": false})
	if w.Chats["c1"].AutoTitle {
		t.Fatal("an explicit false did not clear auto_title")
	}
}

// TestWorkspaceEngineOp checks the chat engine's round trip: an explicit
// value applies, an upsert that omits it leaves the row alone, an empty
// string is a real write (the chat is back on Claude Code), and the
// snapshot keeps the field.
func TestWorkspaceEngineOp(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	apply := func(seq uint64, payload map[string]any) {
		t.Helper()
		op, err := NewOp("workspace", "a", seq, HLC{MS: 100 + int64(seq)}, "chat.upsert", payload)
		if err != nil {
			t.Fatalf("NewOp(seq %d): %v", seq, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(seq %d): %v", seq, err)
		}
	}

	apply(1, map[string]any{"id": "c1", "title": "chat 1", "engine": "agy"})
	if chat := w.Chats["c1"]; chat == nil || chat.Engine != "agy" {
		t.Fatalf("chat after create %+v", chat)
	}
	apply(2, map[string]any{"id": "c1", "title": "renamed"})
	if w.Chats["c1"].Engine != "agy" {
		t.Fatal("a title-only upsert cleared engine")
	}
	raw, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"engine":"agy"`) {
		t.Fatalf("snapshot lost engine: %s", raw)
	}
	var decoded Workspace
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if chat := decoded.Chats["c1"]; chat == nil || chat.Engine != "agy" {
		t.Fatalf("snapshot decode lost engine: %+v", chat)
	}
	apply(3, map[string]any{"id": "c1", "engine": ""})
	if w.Chats["c1"].Engine != "" {
		t.Fatal("an explicit empty engine did not switch the chat back")
	}
}

func TestWorkspaceArchivedAtOp(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	apply := func(seq uint64, payload map[string]any) {
		t.Helper()
		op, err := NewOp("workspace", "a", seq, HLC{MS: 100 + int64(seq)}, "chat.upsert", payload)
		if err != nil {
			t.Fatalf("NewOp(seq %d): %v", seq, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(seq %d): %v", seq, err)
		}
	}

	apply(1, map[string]any{"id": "c1", "title": "chat 1", "archived_at": int64(5000)})
	if chat := w.Chats["c1"]; chat == nil || chat.ArchivedAt != 5000 {
		t.Fatalf("chat after create %+v", chat)
	}
	apply(2, map[string]any{"id": "c1", "title": "renamed"})
	if w.Chats["c1"].ArchivedAt != 5000 {
		t.Fatal("a title-only upsert cleared archived_at")
	}
	raw, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"archived_at":5000`) {
		t.Fatalf("snapshot lost archived_at: %s", raw)
	}
	var decoded Workspace
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if chat := decoded.Chats["c1"]; chat == nil || chat.ArchivedAt != 5000 {
		t.Fatalf("snapshot decode lost archived_at: %+v", chat)
	}

	apply(3, map[string]any{"id": "c1", "archived_at": int64(0)})
	if w.Chats["c1"].ArchivedAt != 0 {
		t.Fatal("an explicit zero did not clear archived_at")
	}
	raw, err = json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"archived_at":0`) {
		t.Fatalf("a cleared row kept JSON value noise: %s", raw)
	}

	visible := NewWorkspace("ws-2", 1000)
	op, err := NewOp("workspace", "a", 1, HLC{MS: 101}, "chat.upsert",
		map[string]any{"id": "c2", "title": "visible"})
	if err != nil {
		t.Fatal(err)
	}
	if err := visible.Apply(op); err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(visible.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"archived_at"`) {
		t.Fatalf("a visible row wrote archived_at: %s", raw)
	}
}

func TestWorkspaceApplyProjectAndChatFields(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	apply := func(device string, seq uint64, hlc HLC, typ string, payload any) {
		t.Helper()
		op, err := NewOp("workspace", device, seq, hlc, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(%s seq %d): %v", typ, seq, err)
		}
	}

	apply("a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
		"id": "p1", "host_id": "h1", "name": "first", "path": "/tmp/p", "created_at": int64(1000),
	})
	apply("a", 2, HLC{MS: 100, Counter: 1}, "chat.upsert", map[string]any{
		"id": "c1", "host_id": "h1", "project_id": "p1", "title": "chat", "created_at": int64(1000),
	})

	apply("a", 3, HLC{MS: 101}, "project.upsert", map[string]any{"id": "p1", "name": "renamed"})
	apply("a", 4, HLC{MS: 99}, "project.upsert", map[string]any{"id": "p1", "name": "stale"})
	apply("a", 5, HLC{MS: 102}, "project.upsert", map[string]any{"id": "p1", "host_id": "h2"})

	p := w.Projects["p1"]
	if p == nil {
		t.Fatal("project p1 missing")
	}
	if p.Name != "renamed" {
		t.Fatalf("project name = %q, want renamed", p.Name)
	}
	if p.Path != "/tmp/p" {
		t.Fatalf("project path = %q, want /tmp/p", p.Path)
	}
	if p.HostID != "h2" {
		t.Fatalf("project host = %q, want h2 (last writer wins)", p.HostID)
	}
	if p.CreatedAt != 1000 {
		t.Fatalf("project created_at = %d, want 1000", p.CreatedAt)
	}

	apply("a", 6, HLC{MS: 103}, "project.delete", map[string]any{"id": "p1"})
	apply("a", 7, HLC{MS: 104}, "project.upsert", map[string]any{"id": "p1", "name": "revived"})
	if !w.Projects["p1"].Deleted {
		t.Fatal("project delete tombstone was revived")
	}

	c := w.Chats["c1"]
	if c == nil {
		t.Fatal("chat c1 missing")
	}
	if c.Title != "chat" || c.HostID != "h1" || c.ProjectID != "p1" {
		t.Fatalf("chat = %+v", c)
	}
	apply("a", 8, HLC{MS: 105}, "chat.upsert", map[string]any{"id": "c1", "title": "chat2"})
	apply("a", 9, HLC{MS: 106}, "chat.delete", map[string]any{"id": "c1"})
	apply("a", 10, HLC{MS: 107}, "chat.upsert", map[string]any{"id": "c1", "title": "late"})
	if !w.Chats["c1"].Deleted {
		t.Fatal("chat delete tombstone was revived")
	}
	if w.Chats["c1"].Title != "chat2" {
		t.Fatalf("late chat update changed title to %q, want chat2", w.Chats["c1"].Title)
	}

	apply("a", 11, HLC{MS: 108}, "host.upsert", map[string]any{
		"id": "h1", "name": "Mac", "kind": "macos", "last_seen_ms": int64(1000),
	})
	apply("a", 12, HLC{MS: 109}, "host.upsert", map[string]any{"id": "h1", "name": "MacBook"})
	h := w.Hosts["h1"]
	if h == nil || h.Name != "MacBook" || h.Kind != "macos" || h.LastSeenMS != 1000 {
		t.Fatalf("host = %+v", h)
	}

	// Device b's seq 2 arrives first and must wait for seq 1.
	apply("b", 2, HLC{MS: 200}, "chat.upsert", map[string]any{
		"id": "c2", "host_id": "h1", "title": "second", "created_at": int64(2000),
	})
	if _, ok := w.Chats["c2"]; ok {
		t.Fatal("buffered chat c2 was applied before its gap")
	}
	apply("b", 1, HLC{MS: 199}, "chat.upsert", map[string]any{
		"id": "c2", "host_id": "h1", "title": "first", "created_at": int64(2000),
	})
	if got := w.Chats["c2"]; got == nil || got.Title != "second" {
		t.Fatalf("chat c2 = %+v, want title second after gap fill", got)
	}

	// Duplicate ops are no-ops.
	apply("a", 1, HLC{MS: 100}, "project.upsert", map[string]any{"id": "p1", "name": "duplicate"})
	if w.Projects["p1"].Name != "renamed" {
		t.Fatalf("duplicate seq changed project name to %q", w.Projects["p1"].Name)
	}
	if w.VV["a"] != 12 || w.VV["b"] != 2 {
		t.Fatalf("vv = %+v, want a:12 b:2", w.VV)
	}
}

// TestWorkspaceProjectMachineLWW pins the machine as an ordinary last-writer
// wins project field: a newer write wins, a stale one loses, an unrelated
// update leaves it alone, and an explicit empty value (the local machine) is
// a real write rather than "no change".
func TestWorkspaceProjectMachineLWW(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	apply := func(device string, seq uint64, hlc HLC, typ string, payload any) {
		t.Helper()
		op, err := NewOp("workspace", device, seq, hlc, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(%s seq %d): %v", typ, seq, err)
		}
	}

	apply("a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
		"id": "p1", "name": "site", "machine": "studio", "path": "/srv/site", "created_at": int64(1000),
	})
	if got := w.Projects["p1"].Machine; got != "studio" {
		t.Fatalf("project machine = %q, want studio", got)
	}

	// A stale machine write loses to the stored stamp.
	apply("a", 2, HLC{MS: 99}, "project.upsert", map[string]any{"id": "p1", "machine": "stale"})
	if got := w.Projects["p1"].Machine; got != "studio" {
		t.Fatalf("stale machine write changed machine to %q", got)
	}

	// A newer machine write wins.
	apply("a", 3, HLC{MS: 101}, "project.upsert", map[string]any{"id": "p1", "machine": "gpu"})
	if got := w.Projects["p1"].Machine; got != "gpu" {
		t.Fatalf("project machine = %q, want gpu", got)
	}

	// An unrelated update leaves the machine alone.
	apply("a", 4, HLC{MS: 102}, "project.upsert", map[string]any{"id": "p1", "name": "renamed"})
	if got := w.Projects["p1"].Machine; got != "gpu" {
		t.Fatalf("name update changed machine to %q", got)
	}

	// An explicit empty value moves the project back to the local machine.
	apply("a", 5, HLC{MS: 103}, "project.upsert", map[string]any{"id": "p1", "machine": ""})
	if got := w.Projects["p1"].Machine; got != "" {
		t.Fatalf("explicit empty machine write = %q, want empty", got)
	}

	// A stale empty write must not clear a newer machine.
	apply("a", 6, HLC{MS: 104}, "project.upsert", map[string]any{"id": "p1", "machine": "studio"})
	apply("a", 7, HLC{MS: 103, Counter: 1}, "project.upsert", map[string]any{"id": "p1", "machine": ""})
	if got := w.Projects["p1"].Machine; got != "studio" {
		t.Fatalf("stale empty write cleared machine to %q", got)
	}
}

// TestWorkspaceHostBindingLWW pins host_id as an ordinary last-writer-wins
// field on both projects and chats: a newer rebind wins, a stale old-host
// write loses, an unrelated update leaves the binding alone, and an equal HLC
// resolves by device like every other field.
func TestWorkspaceHostBindingLWW(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	apply := func(device string, seq uint64, hlc HLC, typ string, payload any) {
		t.Helper()
		op, err := NewOp("workspace", device, seq, hlc, typ, payload)
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(%s seq %d): %v", typ, seq, err)
		}
	}

	apply("a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
		"id": "p1", "host_id": "h1", "name": "site", "path": "/p", "created_at": int64(1000),
	})
	apply("a", 2, HLC{MS: 101}, "chat.upsert", map[string]any{
		"id": "c1", "host_id": "h1", "project_id": "p1", "title": "chat", "created_at": int64(2000),
	})

	// A delayed old-host write from another device loses to the creation.
	apply("b", 1, HLC{MS: 99}, "project.upsert", map[string]any{"id": "p1", "host_id": "old"})
	apply("b", 2, HLC{MS: 100}, "chat.upsert", map[string]any{"id": "c1", "host_id": "old"})
	if got := w.Projects["p1"].HostID; got != "h1" {
		t.Fatalf("project host after stale write = %q, want h1", got)
	}
	if got := w.Chats["c1"].HostID; got != "h1" {
		t.Fatalf("chat host after stale write = %q, want h1", got)
	}

	// A rebind with a newer HLC wins on both rows.
	apply("a", 3, HLC{MS: 102}, "project.upsert", map[string]any{"id": "p1", "host_id": "h2"})
	apply("a", 4, HLC{MS: 103}, "chat.upsert", map[string]any{"id": "c1", "host_id": "h2"})
	if got := w.Projects["p1"].HostID; got != "h2" {
		t.Fatalf("project host after rebind = %q, want h2", got)
	}
	if got := w.Chats["c1"].HostID; got != "h2" {
		t.Fatalf("chat host after rebind = %q, want h2", got)
	}

	// An unrelated update leaves the binding alone.
	apply("a", 5, HLC{MS: 104}, "project.upsert", map[string]any{"id": "p1", "name": "renamed"})
	apply("a", 6, HLC{MS: 104, Counter: 1}, "chat.upsert", map[string]any{"id": "c1", "title": "renamed"})
	if got := w.Projects["p1"].HostID; got != "h2" {
		t.Fatalf("project rename changed host to %q", got)
	}
	if got := w.Chats["c1"].HostID; got != "h2" {
		t.Fatalf("chat rename changed host to %q", got)
	}

	// Equal HLC: the greater device id wins, on projects and chats.
	apply("a", 7, HLC{MS: 105}, "project.upsert", map[string]any{"id": "p1", "host_id": "h3"})
	apply("b", 3, HLC{MS: 105}, "project.upsert", map[string]any{"id": "p1", "host_id": "h4"})
	if got := w.Projects["p1"].HostID; got != "h4" {
		t.Fatalf("project host at equal HLC = %q, want h4 (device b wins)", got)
	}
	apply("a", 8, HLC{MS: 106}, "chat.upsert", map[string]any{"id": "c1", "host_id": "h3"})
	apply("b", 4, HLC{MS: 106}, "chat.upsert", map[string]any{"id": "c1", "host_id": "h4"})
	if got := w.Chats["c1"].HostID; got != "h4" {
		t.Fatalf("chat host at equal HLC = %q, want h4 (device b wins)", got)
	}

	// An explicit empty binding is a real write: it names the legacy local
	// value, not "unchanged".
	apply("a", 9, HLC{MS: 107}, "project.upsert", map[string]any{"id": "p1", "host_id": ""})
	if got := w.Projects["p1"].HostID; got != "" {
		t.Fatalf("explicit empty host write = %q, want empty", got)
	}
}

// TestWorkspaceSnapshotKeepsProjectMachine covers the snapshot file: the
// machine survives a marshal/unmarshal round trip, and a project that never
// named a machine stays empty.
func TestWorkspaceSnapshotKeepsProjectMachine(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	payloads := []map[string]any{
		{"id": "p1", "name": "remote", "machine": "studio", "path": "/srv/site", "created_at": int64(1000)},
		{"id": "p2", "name": "local", "path": "/local", "created_at": int64(2000)},
	}
	for i, payload := range payloads {
		op, err := NewOp("workspace", "a", uint64(i+1), HLC{MS: int64(100 + i)},
			"project.upsert", payload)
		if err != nil {
			t.Fatalf("NewOp: %v", err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply: %v", err)
		}
	}

	raw, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var loaded Workspace
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if got := loaded.Projects["p1"]; got == nil || got.Machine != "studio" {
		t.Fatalf("machine after round trip = %+v, want studio", got)
	}
	if got := loaded.Projects["p2"]; got == nil || got.Machine != "" {
		t.Fatalf("project without a machine = %+v, want empty", got)
	}
}

// TestWorkspaceSnapshotRestoresRowIDs pins the snapshot row identity: the JSON
// carries each id only as its map key, so decoding must write the key back into
// the row.
func TestWorkspaceSnapshotRestoresRowIDs(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	for _, op := range []Op{
		mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{"id": "p1", "name": "one"}),
		mustOp(t, "workspace", "a", 2, HLC{MS: 101}, "chat.upsert", map[string]any{"id": "c1", "title": "chat"}),
		mustOp(t, "workspace", "a", 3, HLC{MS: 102}, "host.upsert", map[string]any{"id": "h1", "name": "host"}),
	} {
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(%s): %v", op.Type, err)
		}
	}

	raw, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var loaded Workspace
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if got := loaded.Projects["p1"]; got == nil || got.ID != "p1" {
		t.Fatalf("project after round trip = %+v, want id p1", got)
	}
	if got := loaded.Chats["c1"]; got == nil || got.ID != "c1" {
		t.Fatalf("chat after round trip = %+v, want id c1", got)
	}
	if got := loaded.Hosts["h1"]; got == nil || got.ID != "h1" {
		t.Fatalf("host after round trip = %+v, want id h1", got)
	}
}

// TestWorkspaceUnmarshalDropsNilRows checks the decoded snapshot is safe to
// apply into: a null row is dropped instead of leaving a nil pointer, and the
// row field stamps are initialized.
func TestWorkspaceUnmarshalDropsNilRows(t *testing.T) {
	var w Workspace
	const raw = `{"schema":1,"projects":{"p1":{"name":"one"},"gone":null},"chats":{},"hosts":{}}`
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := w.Projects["gone"]; ok {
		t.Fatal("a null project row survived the decode")
	}
	if got := w.Projects["p1"]; got == nil || got.Fields == nil {
		t.Fatalf("project after decode = %+v, want initialized fields", got)
	}
}

// TestWorkspaceBotsUpsert pins the multi-bot row shape: a legacy `bot` write
// still lands, a `bots` write replaces the whole list and clears the legacy
// alias in the same op, an upsert without `bots` leaves the list alone, and an
// explicit empty list means "this project has no bots".
func TestWorkspaceBotsUpsert(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	seq := uint64(0)
	apply := func(payload map[string]any) {
		t.Helper()
		seq++
		op, err := NewOp("workspace", "a", seq, HLC{MS: 100 + int64(seq)}, "project.upsert", payload)
		if err != nil {
			t.Fatalf("NewOp(seq %d): %v", seq, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(seq %d): %v", seq, err)
		}
	}

	apply(map[string]any{"id": "p1", "name": "one",
		"bot": map[string]any{"project_id": "p1", "name": "Bot", "created": 1}})
	if proj := w.Projects["p1"]; proj == nil || proj.Bot == nil || len(proj.Bots) != 0 {
		t.Fatalf("legacy bot write = %+v", proj)
	}

	apply(map[string]any{"id": "p1", "bots": []map[string]any{
		{"id": "p1", "project_id": "p1", "name": "Bot", "created": 1},
		{"id": "b2b2b2b2", "project_id": "p1", "name": "Bot 2", "created": 2},
	}})
	proj := w.Projects["p1"]
	if proj == nil || len(proj.Bots) != 2 || proj.Bot != nil {
		t.Fatalf("bots write = %+v, want two records and no legacy alias", proj)
	}
	if proj.Bots[1].ID != "b2b2b2b2" || proj.Bots[1].Name != "Bot 2" {
		t.Fatalf("second bot = %+v", proj.Bots[1])
	}

	// A field-only upsert leaves the list alone.
	apply(map[string]any{"id": "p1", "name": "renamed"})
	if proj := w.Projects["p1"]; len(proj.Bots) != 2 || proj.Name != "renamed" {
		t.Fatalf("field-only upsert = %+v", proj)
	}

	// A legacy writer that still sends `bot` does not erase the list.
	apply(map[string]any{"id": "p1",
		"bot": map[string]any{"project_id": "p1", "name": "old", "created": 1}})
	if proj := w.Projects["p1"]; len(proj.Bots) != 2 || proj.Bot == nil {
		t.Fatalf("legacy write after bots = %+v", proj)
	}

	// An explicit empty list clears the project's bots.
	apply(map[string]any{"id": "p1", "bots": []map[string]any{}})
	if proj := w.Projects["p1"]; len(proj.Bots) != 0 || proj.Bot != nil {
		t.Fatalf("empty bots write = %+v", proj)
	}

	// The legacy alias stays cleared across a snapshot round trip. An empty
	// list is omitted from the JSON (omitempty), so the decoded row is the
	// check: no alias and no records.
	raw, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var loaded Workspace
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if got := loaded.Projects["p1"]; got == nil || got.Bot != nil || len(got.Bots) != 0 {
		t.Fatalf("project after snapshot round trip = %+v", got)
	}
}

// TestWorkspaceChatWorkspaceOp checks the per-chat repository and worktree
// fields: each applies on its own, an upsert that omits them leaves them
// alone, an explicit empty string clears them, and snapshots keep both.
func TestWorkspaceChatWorkspaceOp(t *testing.T) {
	w := NewWorkspace("ws-1", 1000)
	apply := func(seq uint64, payload map[string]any) {
		t.Helper()
		op, err := NewOp("workspace", "a", seq, HLC{MS: 100 + int64(seq)}, "chat.upsert", payload)
		if err != nil {
			t.Fatalf("NewOp(seq %d): %v", seq, err)
		}
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(seq %d): %v", seq, err)
		}
	}

	apply(1, map[string]any{"id": "c1", "title": "chat 1", "repo_path": "/work/repo-a"})
	if chat := w.Chats["c1"]; chat == nil || chat.RepoPath != "/work/repo-a" || chat.WorktreePath != "" {
		t.Fatalf("chat after create %+v", chat)
	}
	apply(2, map[string]any{"id": "c1", "worktree_path": "/work/repo-a-wt"})
	if chat := w.Chats["c1"]; chat.RepoPath != "/work/repo-a" || chat.WorktreePath != "/work/repo-a-wt" {
		t.Fatalf("chat after worktree %+v", chat)
	}
	apply(3, map[string]any{"id": "c1", "title": "renamed"})
	if chat := w.Chats["c1"]; chat.RepoPath != "/work/repo-a" || chat.WorktreePath != "/work/repo-a-wt" {
		t.Fatalf("a title-only upsert cleared workspace %+v", chat)
	}
	raw, err := json.Marshal(w.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"repo_path":"/work/repo-a"`) || !strings.Contains(string(raw), `"worktree_path":"/work/repo-a-wt"`) {
		t.Fatalf("snapshot lost workspace fields: %s", raw)
	}
	// Absent and explicitly empty are different: an empty repo clears it
	// while omitting it earlier left it alone.
	apply(4, map[string]any{"id": "c1", "repo_path": ""})
	if chat := w.Chats["c1"]; chat.RepoPath != "" || chat.WorktreePath != "/work/repo-a-wt" {
		t.Fatalf("explicit repo clear = %+v", chat)
	}
	apply(5, map[string]any{"id": "c1", "worktree_path": ""})
	if chat := w.Chats["c1"]; chat.WorktreePath != "" {
		t.Fatalf("explicit worktree clear = %+v", chat)
	}
}
