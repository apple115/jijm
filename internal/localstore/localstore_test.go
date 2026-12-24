package localstore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/fileutil"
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
	fw.Write(path, []byte(`{"ok":true}`), fileutil.AtomicWriteOptions{DirPerm: 0o700, Perm: 0o600, NoSync: true}, false)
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

func TestChatIndexUsesSQLite(t *testing.T) {
	dir := t.TempDir()
	store, err := doc.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := doc.NewChatDoc("c2")
	op, _ := doc.NewOp("chat-c2", "dev1", 1, doc.HLC{MS: 100}, "item.add", map[string]any{
		"id": "i1", "kind": "user", "author": "dev1", "created_ms": 100,
	})
	_ = chat.Apply(op)
	if err := store.AppendChatOp("c2", op); err != nil {
		t.Fatal(err)
	}
	idx := LoadChatIndex(dir)
	idx.UpdateFromDoc(store, "c2", chat)
	if err := idx.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "chat-index.db")); err != nil {
		t.Fatalf("chat-index.db: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, chatIndexFileName)); !os.IsNotExist(err) {
		t.Fatalf("legacy %s still written: %v", chatIndexFileName, err)
	}
	_ = idx.Close()
	reloaded := LoadChatIndex(dir)
	entry, ok := reloaded.ValidEntry(store, "c2")
	if !ok || entry.VV["dev1"] != 1 || !entry.HasActiveExec {
		t.Fatalf("reloaded entry = %+v, ok=%v", entry, ok)
	}
}

func TestChatIndexFallsBackToLegacyWhenDBIsCorrupt(t *testing.T) {
	dir := t.TempDir()
	legacy := chatIndexFile{Version: chatIndexVersion, Chats: map[string]ChatIndexEntry{
		"c1": {VV: doc.VV{"dev1": 3}},
	}}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, chatIndexFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, chatIndexDBFileName), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	entry, ok := idx.entries["c1"]
	if !ok || entry.VV["dev1"] != 3 {
		t.Fatalf("fallback entry = %+v, ok=%v", entry, ok)
	}
}

func TestChatIndexMigrationCrashWindowIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	idx := LoadChatIndex(dir)
	idx.entries["c1"] = ChatIndexEntry{VV: doc.VV{"dev1": 1}}
	idx.dirty = true
	if err := idx.Save(); err != nil {
		t.Fatal(err)
	}
	_ = idx.Close()
	legacy := chatIndexFile{Version: chatIndexVersion, Chats: map[string]ChatIndexEntry{
		"c1": {VV: doc.VV{"dev1": 1}},
	}}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, chatIndexFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded := LoadChatIndex(dir)
	defer func() { _ = reloaded.Close() }()
	if len(reloaded.entries) != 1 || reloaded.entries["c1"].VV["dev1"] != 1 {
		t.Fatalf("reloaded entries = %+v", reloaded.entries)
	}
}

func TestChatIndexConcurrentLoads(t *testing.T) {
	dir := t.TempDir()
	done := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		go func() {
			idx := LoadChatIndex(dir)
			_ = idx.Close()
			done <- struct{}{}
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent LoadChatIndex deadlocked")
		}
	}
}

func TestServiceCloseReleasesChatIndex(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if svc.index == nil || svc.index.db == nil {
		t.Fatal("service did not open a SQLite chat index")
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	if svc.index.db != nil {
		t.Fatal("Service.Close left the chat index database open")
	}
}

func TestSearchHistoryChatIDsNarrows(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	for _, chat := range []core.Chat{
		{ID: "c1", Title: "one", ProjectID: "p1", BotID: "p1", Created: 1000, Updated: 1000},
		{ID: "c2", Title: "two", ProjectID: "p1", BotID: "p1", Created: 1000, Updated: 1000},
	} {
		if err := svc.CreateChatRow(chat); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatUser, Text: "login flow"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem("c2", core.ChatItem{Kind: core.ChatUser, Text: "deploy pipeline"}); err != nil {
		t.Fatal(err)
	}
	if _, narrowed, err := svc.SearchHistoryChatIDs("p1", "p1", "login"); err != nil || narrowed {
		t.Fatalf("first search narrowed=%v err=%v, want fallback before caches exist", narrowed, err)
	}
	if _, err := svc.BotHistoryRows("p1", "p1"); err != nil {
		t.Fatal(err)
	}
	svc.flushChatItemCache()
	ids, narrowed, err := svc.SearchHistoryChatIDs("p1", "p1", "login")
	if err != nil || !narrowed || len(ids) != 1 || ids[0] != "c1" {
		t.Fatalf("ids=%v narrowed=%v err=%v", ids, narrowed, err)
	}
}

func TestCheckChatIndex(t *testing.T) {
	dir := t.TempDir()
	idx := LoadChatIndex(dir)
	idx.entries["c1"] = ChatIndexEntry{VV: doc.VV{"dev1": 1}}
	idx.dirty = true
	if err := idx.Save(); err != nil {
		t.Fatal(err)
	}
	_ = idx.Close()
	if err := CheckChatIndex(dir); err != nil {
		t.Fatalf("healthy index: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, chatIndexDBFileName), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckChatIndex(dir); err == nil {
		t.Fatal("corrupt index reported healthy")
	}
}

func TestCheckChatIndexDoesNotWriteSidecars(t *testing.T) {
	dir := t.TempDir()
	idx := LoadChatIndex(dir)
	idx.entries["c1"] = ChatIndexEntry{VV: doc.VV{"dev1": 1}}
	idx.dirty = true
	if err := idx.Save(); err != nil {
		t.Fatal(err)
	}
	_ = idx.Close()
	dbPath := filepath.Join(dir, chatIndexDBFileName)
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := CheckChatIndex(dir); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(dbPath + suffix); !os.IsNotExist(err) {
			t.Fatalf("CheckChatIndex created %s", suffix)
		}
	}
}

func TestStartupPruneDropsCachedRows(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CreateChatRow(core.Chat{ID: "c1", Title: "gone", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatUser, Text: "secret"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, "c1")
	svc.mu.Unlock()
	if _, err := svc.LoadChatItems("c1"); err != nil {
		t.Fatal(err)
	}
	chat, err := svc.ChatDoc("c1")
	if err != nil {
		t.Fatal(err)
	}
	vv := chat.VV
	svc.mu.Lock()
	_, err = svc.removeChatLocked("c1")
	svc.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	if _, ok := reopened.index.LoadChatItems("c1", vv); ok {
		t.Fatal("cached rows survived the startup tombstone prune")
	}
}

func TestChatIndexMigratesLegacyJSON(t *testing.T) {
	dir := t.TempDir()
	legacy := chatIndexFile{Version: chatIndexVersion, Chats: map[string]ChatIndexEntry{
		"c1": {VV: doc.VV{"dev1": 2}, MaxHLC: doc.HLC{MS: 5}},
	}}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, chatIndexFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	idx := LoadChatIndex(dir)
	entry, ok := idx.entries["c1"]
	if !ok || entry.VV["dev1"] != 2 {
		t.Fatalf("imported entry = %+v, ok=%v", entry, ok)
	}
	_ = idx.Close()
	if _, err := os.Stat(filepath.Join(dir, chatIndexDBFileName)); err != nil {
		t.Fatalf("chat-index.db: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, chatIndexFileName+".migrated")); err != nil {
		t.Fatalf("legacy index was not retired: %v", err)
	}
	reloaded := LoadChatIndex(dir)
	defer func() { _ = reloaded.Close() }()
	if _, ok := reloaded.entries["c1"]; !ok {
		t.Fatal("migrated entry missing after reload")
	}
}
