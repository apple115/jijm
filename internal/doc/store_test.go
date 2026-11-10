package doc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreSnapshotOpsAndCompaction(t *testing.T) {
	t.Run("workspace", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWorkspace("ws", 1000)
		op1 := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
			"id": "p1", "host_id": "h1", "name": "one", "path": "/tmp/p", "created_at": int64(1000),
		})
		if err := w.Apply(op1); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveWorkspace(w); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendWorkspaceOp(op1); err != nil {
			t.Fatal(err)
		}
		op2 := mustOp(t, "workspace", "a", 2, HLC{MS: 101}, "project.upsert", map[string]any{
			"id": "p1", "name": "two",
		})
		if err := w.Apply(op2); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendWorkspaceOp(op2); err != nil {
			t.Fatal(err)
		}

		loaded, err := s.LoadWorkspace()
		if err != nil {
			t.Fatal(err)
		}
		if got := loaded.Projects["p1"].Name; got != "two" {
			t.Fatalf("loaded name = %q, want two", got)
		}
		if loaded.VV["a"] != 2 {
			t.Fatalf("loaded vv = %+v, want a:2", loaded.VV)
		}

		// A partial last line is ignored.
		opsPath := filepath.Join(dir, "workspace.ops.jsonl")
		info, err := os.Stat(opsPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(opsPath, info.Size()-5); err != nil {
			t.Fatal(err)
		}
		ops, err := s.ReadWorkspaceOps()
		if err != nil {
			t.Fatalf("partial tail: %v", err)
		}
		if len(ops) != 1 {
			t.Fatalf("ops after partial tail = %d, want 1", len(ops))
		}
		loaded, err = s.LoadWorkspace()
		if err != nil {
			t.Fatal(err)
		}
		if got := loaded.Projects["p1"].Name; got != "one" {
			t.Fatalf("name after partial tail = %q, want one", got)
		}

		// A corrupt middle line is an error.
		bad := mustJSON(t, op1) + "\n{bad}\n" + mustJSON(t, op2) + "\n"
		if err := os.WriteFile(opsPath, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReadWorkspaceOps(); err == nil {
			t.Fatal("corrupt middle line was accepted")
		}
	})

	t.Run("chat", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		c := NewChatDoc("c1")
		op1 := mustOp(t, "chat-c1", "a", 1, HLC{MS: 100}, "item.add", map[string]any{
			"id": "i1", "kind": "user", "author": "a", "created_ms": int64(1000),
		})
		if err := c.Apply(op1); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveChat(c); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendChatOp("c1", op1); err != nil {
			t.Fatal(err)
		}
		op2 := mustOp(t, "chat-c1", "a", 2, HLC{MS: 101}, "item.text", map[string]any{
			"id": "i1", "device": "a", "seq": uint64(1), "hlc": HLC{MS: 101}, "text": "hello",
		})
		if err := c.Apply(op2); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendChatOp("c1", op2); err != nil {
			t.Fatal(err)
		}
		oldOps, err := s.ReadChatOps("c1")
		if err != nil {
			t.Fatal(err)
		}
		if len(oldOps) != 2 {
			t.Fatalf("old ops = %d, want 2", len(oldOps))
		}

		loaded, err := s.LoadChat("c1")
		if err != nil {
			t.Fatal(err)
		}
		if got := loaded.Items["i1"].MaterializedText(); got != "hello" {
			t.Fatalf("loaded text = %q, want hello", got)
		}
		if loaded.VV["a"] != 2 {
			t.Fatalf("loaded vv = %+v, want a:2", loaded.VV)
		}

		opsPath := filepath.Join(dir, "chat-c1.ops.jsonl")
		info, err := os.Stat(opsPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(opsPath, info.Size()-5); err != nil {
			t.Fatal(err)
		}
		loaded, err = s.LoadChat("c1")
		if err != nil {
			t.Fatal(err)
		}
		if got := loaded.Items["i1"].MaterializedText(); got != "" {
			t.Fatalf("text after partial tail = %q, want empty", got)
		}

		// Compaction writes the snapshot, clears ops, and replay is idempotent.
		if err := s.CompactChat(c); err != nil {
			t.Fatal(err)
		}
		ops, err := s.ReadChatOps("c1")
		if err != nil {
			t.Fatal(err)
		}
		if len(ops) != 0 {
			t.Fatalf("ops after compact = %d, want 0", len(ops))
		}
		loaded, err = s.LoadChat("c1")
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range oldOps {
			if err := loaded.Apply(op); err != nil {
				t.Fatal(err)
			}
		}
		if got := loaded.Items["i1"].MaterializedText(); got != "hello" {
			t.Fatalf("text after replay = %q, want hello", got)
		}
		if loaded.VV["a"] != 2 {
			t.Fatalf("vv after replay = %+v, want a:2", loaded.VV)
		}
	})

	t.Run("backup", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		w1 := NewWorkspace("ws", 1000)
		op := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
			"id": "p1", "host_id": "h1", "name": "one", "path": "/tmp/p", "created_at": int64(1000),
		})
		if err := w1.Apply(op); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveWorkspace(w1); err != nil {
			t.Fatal(err)
		}
		w2 := w1.Snapshot()
		w2.Projects["p1"].Name = "two"
		if err := s.SaveWorkspace(&w2); err != nil {
			t.Fatal(err)
		}
		bak := filepath.Join(dir, "workspace.snapshot.json.bak")
		data, err := os.ReadFile(bak)
		if err != nil {
			t.Fatalf("read .bak: %v", err)
		}
		var old Workspace
		if err := json.Unmarshal(data, &old); err != nil {
			t.Fatalf("decode .bak: %v", err)
		}
		if got := old.Projects["p1"].Name; got != "one" {
			t.Fatalf(".bak name = %q, want one", got)
		}
	})
}

func mustOp(t *testing.T, doc, device string, seq uint64, hlc HLC, typ string, payload any) Op {
	t.Helper()
	op, err := NewOp(doc, device, seq, hlc, typ, payload)
	if err != nil {
		t.Fatal(err)
	}
	return op
}

func mustJSON(t *testing.T, op Op) string {
	t.Helper()
	data, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
