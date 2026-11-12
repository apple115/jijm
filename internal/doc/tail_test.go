package doc

import (
	"os"
	"path/filepath"
	"testing"
)

// TestReadWorkspaceOpsTail covers the bounded history scan: a window that
// starts inside a line drops that fragment, a window that starts on a line
// boundary keeps the op beginning there, and a non-positive bound reads the
// whole log.
func TestReadWorkspaceOpsTail(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ops := []Op{
		mustOp(t, "workspace", "a", 1, HLC{MS: 100}, "chat.upsert", map[string]any{
			"id": "c1", "project_id": "p1"}),
		mustOp(t, "workspace", "a", 2, HLC{MS: 101}, "chat.upsert", map[string]any{
			"id": "c1", "project_id": ""}),
		mustOp(t, "workspace", "a", 3, HLC{MS: 102}, "chat.upsert", map[string]any{
			"id": "c2", "project_id": "p2"}),
	}
	for _, op := range ops {
		if err := s.AppendWorkspaceOp(op); err != nil {
			t.Fatal(err)
		}
	}
	second := mustJSON(t, ops[1]) + "\n"
	third := mustJSON(t, ops[2]) + "\n"

	tail, err := s.ReadWorkspaceOpsTail(int64(len(third) + len(second)/2))
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 1 || tail[0].Seq != 3 {
		t.Fatalf("mid-line window = %+v, want only seq 3", tail)
	}

	tail, err = s.ReadWorkspaceOpsTail(int64(len(second) + len(third)))
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 2 || tail[0].Seq != 2 || tail[1].Seq != 3 {
		t.Fatalf("boundary window = %+v, want seq 2 and 3", tail)
	}

	all, err := s.ReadWorkspaceOpsTail(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Seq != 1 || all[2].Seq != 3 {
		t.Fatalf("unbounded read = %+v, want every op", all)
	}

	if err := os.Remove(filepath.Join(dir, "workspace.ops.jsonl")); err != nil {
		t.Fatal(err)
	}
	missing, err := s.ReadWorkspaceOpsTail(1024)
	if err != nil || len(missing) != 0 {
		t.Fatalf("missing log = %+v, %v; want no ops and no error", missing, err)
	}
}
