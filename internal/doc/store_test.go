package doc

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkReadChatOps(b *testing.B) {
	store, err := OpenStore(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	const count = 2048
	var log strings.Builder
	value := strings.Repeat("output ", 70)
	for seq := 1; seq <= count; seq++ {
		fmt.Fprintf(&log, `{"v":1,"doc":"chat-bench","device":"local-device","seq":%d,"hlc":{"ms":100,"counter":0},"type":"item.field","payload":{"id":"row","field":"tool_summary","value":%q}}`+"\n", seq, value)
	}
	if err := os.WriteFile(store.chatOpsPath("bench"), []byte(log.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(log.Len()))
	for b.Loop() {
		ops, err := store.ReadChatOps("bench")
		if err != nil || len(ops) != count || ops[count-1].Seq != count {
			b.Fatalf("ReadChatOps: got %d ops, err %v", len(ops), err)
		}
	}
}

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

func TestStoreAppendAfterPartialTail(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	op1 := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
		"id": "p1", "host_id": "h1", "name": "one", "path": "/p", "created_at": int64(1000),
	})
	op2 := mustOp(t, "workspace", "a", 2, HLC{MS: 101}, "project.upsert", map[string]any{
		"id": "p1", "name": "two",
	})
	if err := s.AppendWorkspaceOp(op1); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendWorkspaceOp(op2); err != nil {
		t.Fatal(err)
	}
	opsPath := filepath.Join(dir, "workspace.ops.jsonl")
	info, err := os.Stat(opsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(opsPath, info.Size()-5); err != nil {
		t.Fatal(err)
	}
	if ops, err := s.ReadWorkspaceOps(); err != nil || len(ops) != 1 {
		t.Fatalf("partial tail: ops=%d err=%v, want 1 op", len(ops), err)
	}

	op3 := mustOp(t, "workspace", "a", 2, HLC{MS: 102}, "project.upsert", map[string]any{
		"id": "p1", "name": "three",
	})
	if err := s.AppendWorkspaceOp(op3); err != nil {
		t.Fatal(err)
	}
	ops, err := s.ReadWorkspaceOps()
	if err != nil {
		t.Fatalf("read after append: %v", err)
	}
	if len(ops) != 2 || ops[1].Seq != 2 {
		t.Fatalf("ops after append = %+v, want op1 and seq 2", ops)
	}
	loaded, err := s.LoadWorkspace()
	if err != nil {
		t.Fatalf("load after append: %v", err)
	}
	if got := loaded.Projects["p1"].Name; got != "three" {
		t.Fatalf("name after append = %q, want three", got)
	}
}

func TestStoreRejectsCorruptFinalLineWithNewline(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	op := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
		"id": "p1", "name": "one",
	})
	opsPath := filepath.Join(dir, "workspace.ops.jsonl")
	if err := os.WriteFile(opsPath, []byte(mustJSON(t, op)+"\n{bad}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadWorkspaceOps(); err == nil {
		t.Fatal("corrupt final line with newline was accepted")
	}
}

func TestStoreCompactPreservesPending(t *testing.T) {
	t.Run("workspace", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWorkspace("ws", 1000)
		late := mustOp(t, "workspace", "a", 2, HLC{MS: 101}, "project.upsert", map[string]any{
			"id": "p1", "name": "late",
		})
		if err := w.Apply(late); err != nil {
			t.Fatal(err)
		}
		if err := s.CompactWorkspace(w); err != nil {
			t.Fatal(err)
		}
		loaded, err := s.LoadWorkspace()
		if err != nil {
			t.Fatal(err)
		}
		first := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
			"id": "p1", "host_id": "h1", "name": "first",
		})
		if err := loaded.Apply(first); err != nil {
			t.Fatal(err)
		}
		if got := loaded.Projects["p1"].Name; got != "late" {
			t.Fatalf("name after compact = %q, want late", got)
		}
		if loaded.VV["a"] != 2 {
			t.Fatalf("vv after compact = %+v, want a:2", loaded.VV)
		}
	})

	t.Run("chat", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		c := NewChatDoc("c1")
		late := mustOp(t, "chat-c1", "a", 2, HLC{MS: 101}, "item.text", map[string]any{
			"id": "i1", "device": "a", "seq": uint64(1), "hlc": HLC{MS: 101}, "text": "later",
		})
		if err := c.Apply(late); err != nil {
			t.Fatal(err)
		}
		if err := s.CompactChat(c); err != nil {
			t.Fatal(err)
		}
		loaded, err := s.LoadChat("c1")
		if err != nil {
			t.Fatal(err)
		}
		first := mustOp(t, "chat-c1", "a", 1, HLC{MS: 100}, "item.add", map[string]any{
			"id": "i1", "kind": "user", "author": "a", "created_ms": int64(1000),
		})
		if err := loaded.Apply(first); err != nil {
			t.Fatal(err)
		}
		if got := loaded.Items["i1"].MaterializedText(); got != "later" {
			t.Fatalf("text after compact = %q, want later", got)
		}
		if loaded.VV["a"] != 2 {
			t.Fatalf("vv after compact = %+v, want a:2", loaded.VV)
		}
	})
}

// TestStoreCompactionKeepsBackupCurrent covers the recovery window compaction
// opens: the truncated log keeps only pending ops, so the snapshot is the only
// copy of every applied op. A corrupt primary must fall back to a backup that
// is at least as new as that snapshot, or the writes between the previous and
// the compacted snapshot vanish.
func TestStoreCompactionKeepsBackupCurrent(t *testing.T) {
	t.Run("workspace", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWorkspace("ws", 1000)
		first := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
			"id": "p1", "host_id": "h1", "name": "one", "path": "/p", "created_at": int64(1000),
		})
		if err := w.Apply(first); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveWorkspace(w); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendWorkspaceOp(first); err != nil {
			t.Fatal(err)
		}
		second := mustOp(t, "workspace", "a", 2, HLC{MS: 101}, "project.upsert", map[string]any{
			"id": "p1", "name": "two",
		})
		if err := w.Apply(second); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendWorkspaceOp(second); err != nil {
			t.Fatal(err)
		}
		if err := s.CompactWorkspace(w); err != nil {
			t.Fatal(err)
		}
		snapshotPath := filepath.Join(dir, "workspace.snapshot.json")
		if err := os.WriteFile(snapshotPath, []byte("{bad}"), 0600); err != nil {
			t.Fatal(err)
		}
		loaded, err := s.LoadWorkspace()
		if err != nil {
			t.Fatalf("load with corrupt compacted snapshot: %v", err)
		}
		if got := loaded.Projects["p1"].Name; got != "two" {
			t.Fatalf("name from backup = %q, want two: the backup is older than the truncated log", got)
		}
		if loaded.VV["a"] != 2 {
			t.Fatalf("vv from backup = %+v, want a:2", loaded.VV)
		}
	})

	t.Run("chat", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		c := NewChatDoc("c1")
		add := mustOp(t, "chat-c1", "a", 1, HLC{MS: 100}, "item.add", map[string]any{
			"id": "i1", "kind": "user", "author": "a", "created_ms": int64(1000),
		})
		if err := c.Apply(add); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveChat(c); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendChatOp("c1", add); err != nil {
			t.Fatal(err)
		}
		text := mustOp(t, "chat-c1", "a", 2, HLC{MS: 101}, "item.text", map[string]any{
			"id": "i1", "device": "a", "seq": uint64(1), "hlc": HLC{MS: 101}, "text": "hello",
		})
		if err := c.Apply(text); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendChatOp("c1", text); err != nil {
			t.Fatal(err)
		}
		if err := s.CompactChat(c); err != nil {
			t.Fatal(err)
		}
		snapshotPath := filepath.Join(dir, "chat-c1.snapshot.json")
		if err := os.WriteFile(snapshotPath, []byte("{bad}"), 0600); err != nil {
			t.Fatal(err)
		}
		loaded, err := s.LoadChat("c1")
		if err != nil {
			t.Fatalf("load with corrupt compacted snapshot: %v", err)
		}
		if got := loaded.Items["i1"].MaterializedText(); got != "hello" {
			t.Fatalf("text from backup = %q, want hello: the backup is older than the truncated log", got)
		}
		if loaded.VV["a"] != 2 {
			t.Fatalf("vv from backup = %+v, want a:2", loaded.VV)
		}
	})
}

func TestStoreRebuildsFromOps(t *testing.T) {
	t.Run("missing snapshot", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		op := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
			"id": "p1", "host_id": "h1", "name": "one", "path": "/p", "created_at": int64(1000),
		})
		if err := s.AppendWorkspaceOp(op); err != nil {
			t.Fatal(err)
		}
		loaded, err := s.LoadWorkspace()
		if err != nil {
			t.Fatalf("load with no snapshot: %v", err)
		}
		if got := loaded.Projects["p1"].Name; got != "one" {
			t.Fatalf("name after rebuild = %q, want one", got)
		}
	})

	t.Run("corrupt snapshot with no backup", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWorkspace("ws", 1000)
		op := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
			"id": "p1", "host_id": "h1", "name": "one", "path": "/p", "created_at": int64(1000),
		})
		if err := w.Apply(op); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveWorkspace(w); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendWorkspaceOp(op); err != nil {
			t.Fatal(err)
		}
		snapshotPath := filepath.Join(dir, "workspace.snapshot.json")
		if err := os.WriteFile(snapshotPath, []byte("{bad}"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoadWorkspace(); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("load with corrupt snapshot and no backup = %v, want ErrCorrupt", err)
		}
		if data, err := os.ReadFile(snapshotPath); err != nil || string(data) != "{bad}" {
			t.Fatalf("corrupt snapshot was modified: %q, %v", data, err)
		}
	})

	t.Run("corrupt snapshot and backup", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		w := NewWorkspace("ws", 1000)
		if err := s.SaveWorkspace(w); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveWorkspace(w); err != nil {
			t.Fatal(err)
		}
		snapshotPath := filepath.Join(dir, "workspace.snapshot.json")
		for _, path := range []string{snapshotPath, snapshotPath + ".bak"} {
			if err := os.WriteFile(path, []byte("{bad}"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.LoadWorkspace(); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("load with both snapshots corrupt = %v, want ErrCorrupt", err)
		}
		for _, path := range []string{snapshotPath, snapshotPath + ".bak"} {
			if data, err := os.ReadFile(path); err != nil || string(data) != "{bad}" {
				t.Fatalf("%s was modified: %q, %v", path, data, err)
			}
		}
	})

	t.Run("corrupt chat snapshot and backup", func(t *testing.T) {
		dir := t.TempDir()
		s, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		c := NewChatDoc("c1")
		if err := s.SaveChat(c); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveChat(c); err != nil {
			t.Fatal(err)
		}
		snapshotPath := filepath.Join(dir, "chat-c1.snapshot.json")
		for _, path := range []string{snapshotPath, snapshotPath + ".bak"} {
			if err := os.WriteFile(path, []byte("{bad}"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.LoadChat("c1"); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("load with both chat snapshots corrupt = %v, want ErrCorrupt", err)
		}
	})
}

func TestStoreFallsBackToBackup(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorkspace("ws", 1000)
	op := mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{
		"id": "p1", "host_id": "h1", "name": "one", "path": "/p", "created_at": int64(1000),
	})
	if err := w.Apply(op); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveWorkspace(w); err != nil {
		t.Fatal(err)
	}
	updated := w.Snapshot()
	updated.Projects["p1"].Name = "two"
	if err := s.SaveWorkspace(&updated); err != nil {
		t.Fatal(err)
	}
	snapshotPath := filepath.Join(dir, "workspace.snapshot.json")
	if err := os.WriteFile(snapshotPath, []byte("{bad}"), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadWorkspace()
	if err != nil {
		t.Fatalf("load with corrupt primary: %v", err)
	}
	if got := loaded.Projects["p1"].Name; got != "one" {
		t.Fatalf("name from backup = %q, want one", got)
	}
	if data, err := os.ReadFile(snapshotPath + ".corrupt"); err != nil || string(data) != "{bad}" {
		t.Fatalf("corrupt primary was not preserved: %q, %v", data, err)
	}
	if err := s.SaveWorkspace(loaded); err != nil {
		t.Fatal(err)
	}
	bak, err := os.ReadFile(snapshotPath + ".bak")
	if err != nil {
		t.Fatalf("read .bak after save: %v", err)
	}
	var fromBackup Workspace
	if err := json.Unmarshal(bak, &fromBackup); err != nil {
		t.Fatalf("decode .bak after save: %v", err)
	}
	if got := fromBackup.Projects["p1"].Name; got != "one" {
		t.Fatalf(".bak after save = %q, want the good backup one", got)
	}
}

// TestStoreWorkspaceSnapshotRestoresRowIDs checks the snapshot file path: a
// workspace loaded from disk must carry its map keys as the row ids.
func TestStoreWorkspaceSnapshotRestoresRowIDs(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorkspace("ws", 1000)
	for _, op := range []Op{
		mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "project.upsert", map[string]any{"id": "p1", "name": "one"}),
		mustOp(t, "workspace", "a", 2, HLC{MS: 101}, "chat.upsert", map[string]any{"id": "c1", "title": "chat"}),
		mustOp(t, "workspace", "a", 3, HLC{MS: 102}, "host.upsert", map[string]any{"id": "h1", "name": "host"}),
	} {
		if err := w.Apply(op); err != nil {
			t.Fatalf("Apply(%s): %v", op.Type, err)
		}
	}
	if err := s.SaveWorkspace(w); err != nil {
		t.Fatalf("SaveWorkspace: %v", err)
	}
	loaded, err := s.LoadWorkspace()
	if err != nil {
		t.Fatalf("LoadWorkspace: %v", err)
	}
	if got := loaded.Projects["p1"]; got == nil || got.ID != "p1" {
		t.Fatalf("project after load = %+v, want id p1", got)
	}
	if got := loaded.Chats["c1"]; got == nil || got.ID != "c1" {
		t.Fatalf("chat after load = %+v, want id c1", got)
	}
	if got := loaded.Hosts["h1"]; got == nil || got.ID != "h1" {
		t.Fatalf("host after load = %+v, want id h1", got)
	}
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
