package doc

import "testing"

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
	if p.HostID != "h1" {
		t.Fatalf("project host = %q, want h1 (immutable)", p.HostID)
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
