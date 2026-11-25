package localstore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/fsutil"
)

func TestOpWriterBatchAndCompactOrder(t *testing.T) {
	dir := t.TempDir()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := NewOpWriter(store, 20*time.Millisecond)
	defer func() { _ = w.Close(context.Background()) }()

	chat := doc.NewChatDoc("c1")
	op1, err := doc.NewOp("chat-c1", "dev1", 1, doc.HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "assistant", "author": "dev1", "created_ms": 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Apply(op1); err != nil {
		t.Fatal(err)
	}
	op2, err := doc.NewOp("chat-c1", "dev1", 2, doc.HLC{MS: 101}, "item.text", map[string]any{
		"id": "i1", "device": "dev1", "seq": 1, "text": "hello ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Apply(op2); err != nil {
		t.Fatal(err)
	}
	w.AppendChatOps("c1", []doc.Op{op1, op2}, false)
	w.CompactChat("c1", chat.CloneSnapshot(), chat.PendingOps())

	op3, err := doc.NewOp("chat-c1", "dev1", 3, doc.HLC{MS: 102}, "item.text", map[string]any{
		"id": "i1", "device": "dev1", "seq": 2, "text": "world",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.Apply(op3); err != nil {
		t.Fatal(err)
	}
	w.AppendChatOp("c1", op3, true)

	if err := w.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadChat("c1")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.VV["dev1"] != 3 {
		t.Fatalf("got vv %v, want 3", loaded.VV)
	}
	if len(loaded.Items["i1"].Text) != 2 {
		t.Fatalf("got %d text chunks, want 2", len(loaded.Items["i1"].Text))
	}
}

func TestChatIndexStampValidation(t *testing.T) {
	dir := t.TempDir()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := doc.NewChatDoc("c2")
	op1, _ := doc.NewOp("chat-c2", "dev1", 1, doc.HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "user", "author": "dev1", "created_ms": 100,
	})
	_ = chat.Apply(op1)
	if err := store.AppendChatOp("c2", op1); err != nil {
		t.Fatal(err)
	}

	idx := LoadChatIndex(dir)
	idx.UpdateFromDoc(store, "c2", chat)
	if err := idx.Save(); err != nil {
		t.Fatal(err)
	}

	reloaded := LoadChatIndex(dir)
	entry, ok := reloaded.ValidEntry(store, "c2")
	if !ok {
		t.Fatal("expected valid index entry")
	}
	if entry.VV["dev1"] != 1 || !entry.HasActiveExec {
		t.Fatalf("unexpected entry: %+v", entry)
	}

	op2, _ := doc.NewOp("chat-c2", "dev1", 2, doc.HLC{MS: 101}, "item.text", map[string]any{
		"id": "i1", "device": "dev1", "seq": 1, "text": "x",
	})
	if err := store.AppendChatOp("c2", op2); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.ValidEntry(store, "c2"); ok {
		t.Fatal("expected stale index entry after file change")
	}
}

func TestWorkspaceViewAndAsyncFileWriter(t *testing.T) {
	ws := doc.NewWorkspace("ws1", 1)
	ws.Hosts["h1"] = &doc.Host{ID: "h1", Name: "MacMini"}
	ws.Projects["p1"] = &doc.Project{ID: "p1", Name: "jijm", HostID: "h1"}
	ws.TerminalPresets = map[string]*doc.TerminalPreset{
		"tp1": {ID: "tp1", Name: "agy", Command: "agy", CreatedAt: 10},
	}

	view := NewWorkspaceView()
	view.Update(ws)
	if got := view.HostName("h1"); got != "MacMini" {
		t.Fatalf("HostName = %q, want MacMini", got)
	}
	if got := view.ProjectHostBinding("p1"); got != "h1" {
		t.Fatalf("ProjectHostBinding = %q, want h1", got)
	}
	if presets := view.TerminalPresets(); len(presets) != 1 || presets[0].Name != "agy" {
		t.Fatalf("TerminalPresets = %+v", presets)
	}

	fw := NewAsyncFileWriter(15 * time.Millisecond)
	path := filepath.Join(t.TempDir(), "sub", "cfg.json")
	fw.Write(path, []byte(`{"ok":true}`), fsutil.AtomicWriteOptions{DirPerm: 0o700, Perm: 0o600, NoSync: true}, false)
	raw, err := fw.ReadPendingOrDisk(path)
	if err != nil || string(raw) != `{"ok":true}` {
		t.Fatalf("ReadPendingOrDisk = %q, %v", string(raw), err)
	}
	if err := fw.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(path)
	if err != nil || string(disk) != `{"ok":true}` {
		t.Fatalf("disk = %q, %v", string(disk), err)
	}
}
