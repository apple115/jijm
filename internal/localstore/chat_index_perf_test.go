package localstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func TestChatIndexConcurrentReadWhileWriterBlocked(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Application Support", "jijm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()

	vv := doc.VV{"dev1": 1}
	items := []core.ChatItem{{
		ID:    "doc:i1",
		DocID: "i1",
		Kind:  core.ChatUser,
		Text:  "needle-term message inside space path",
		Time:  time.UnixMilli(1700000000000),
	}}
	if err := idx.StoreChatItems("c1", items, vv); err != nil {
		t.Fatal(err)
	}

	tx, err := idx.dbHandle().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO chat_item_meta (chat_id, vv) VALUES ('writer-lock', '{}')`); err != nil {
		t.Fatal(err)
	}

	type loadRes struct {
		items []core.ChatItem
		ok    bool
	}
	loadCh := make(chan loadRes, 1)
	go func() {
		got, ok := idx.LoadChatItems("c1", vv)
		loadCh <- loadRes{items: got, ok: ok}
	}()

	type searchRes struct {
		hits []ChatSearchHit
		ok   bool
		err  error
	}
	searchCh := make(chan searchRes, 1)
	go func() {
		hits, ok, err := idx.SearchChatItems("needle-term", 10)
		searchCh <- searchRes{hits: hits, ok: ok, err: err}
	}()

	select {
	case res := <-loadCh:
		if !res.ok || len(res.items) != 1 || res.items[0].Text != items[0].Text {
			t.Fatalf("concurrent LoadChatItems = ok=%v items=%+v", res.ok, res.items)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("LoadChatItems blocked while writer transaction was open")
	}

	select {
	case res := <-searchCh:
		if res.err != nil || !res.ok || len(res.hits) != 1 || res.hits[0].ChatID != "c1" {
			t.Fatalf("concurrent SearchChatItems = hits=%+v ok=%v err=%v", res.hits, res.ok, res.err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("SearchChatItems blocked while writer transaction was open")
	}
}

func TestAppendChatItemDoesNotBlockOnCacheWriter(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	for _, id := range []string{"c1", "c2"} {
		if err := svc.CreateChatRow(core.Chat{ID: id, Title: id, Created: 1000, Updated: 1000}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatUser, Text: "cached-c1"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Step 1: hold SQLite writer lock during c1's cache write, verify AppendChatItem("c2") returns immediately.
	svc.mu.Lock()
	delete(svc.chats, "c1")
	started := make(chan struct{})
	release := make(chan struct{})
	realCache := svc.storeChatItemCache
	var once sync.Once
	svc.chatItemCache = func(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error {
		if chatID == "c1" {
			tx, err := svc.index.dbHandle().Begin()
			if err != nil {
				return err
			}
			_, _ = tx.Exec(`INSERT OR REPLACE INTO chat_item_meta (chat_id, vv) VALUES ('__tx_lock__', '{}')`)
			once.Do(func() { close(started) })
			<-release
			_ = tx.Rollback()
		}
		return realCache(chatID, items, vv, gen)
	}
	svc.mu.Unlock()

	if _, err := svc.LoadChatItems("c1"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("c1 cache write never started")
	}

	appendErr := make(chan error, 1)
	go func() {
		_, err := svc.AppendChatItem("c2", core.ChatItem{Kind: core.ChatUser, Text: "nonblocking-c2"})
		appendErr <- err
	}()
	select {
	case err := <-appendErr:
		if err != nil {
			close(release)
			t.Fatal(err)
		}
	case <-time.After(300 * time.Millisecond):
		close(release)
		t.Fatal("AppendChatItem(c2) blocked on held cache SQLite writer")
	}
	close(release)
	svc.flushChatItemCache()
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Capture c1's current VV before invalidation, confirm it is cached.
	docC1, err := svc.ChatDoc("c1")
	if err != nil {
		t.Fatal(err)
	}
	if !svc.index.HasChatItems("c1") {
		t.Fatal("expected c1 to be cached after flushChatItemCache")
	}

	// Step 2: hold SQLite writer lock on c2's cache write, verify AppendChatItem("c1")
	// invalidates cached c1 in O(1) without blocking, and clears SQLite after writer frees.
	svc.mu.Lock()
	delete(svc.chats, "c2")
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	var once2 sync.Once
	svc.chatItemCache = func(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error {
		if chatID == "c2" {
			tx, err := svc.index.dbHandle().Begin()
			if err != nil {
				return err
			}
			_, _ = tx.Exec(`INSERT OR REPLACE INTO chat_item_meta (chat_id, vv) VALUES ('__tx_lock2__', '{}')`)
			once2.Do(func() { close(started2) })
			<-release2
			_ = tx.Rollback()
		}
		return realCache(chatID, items, vv, gen)
	}
	svc.mu.Unlock()

	if _, err := svc.LoadChatItems("c2"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started2:
	case <-time.After(2 * time.Second):
		t.Fatal("c2 cache write never started")
	}

	invErr := make(chan error, 1)
	go func() {
		_, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatUser, Text: "invalidate-c1"})
		invErr <- err
	}()
	select {
	case err := <-invErr:
		if err != nil {
			close(release2)
			t.Fatal(err)
		}
	case <-time.After(300 * time.Millisecond):
		close(release2)
		t.Fatal("AppendChatItem(c1) blocked on invalidating cached c1 while writer busy")
	}

	if svc.index.HasChatItems("c1") {
		close(release2)
		t.Fatal("HasChatItems(c1) still true after async invalidation")
	}
	if _, ok := svc.index.LoadChatItems("c1", docC1.VV); ok {
		close(release2)
		t.Fatal("LoadChatItems(c1) served stale invalidated entry")
	}

	close(release2)
	svc.flushChatItemCache()
	for _, table := range []string{"chat_items", "chat_fts", "chat_fts_map", "chat_item_meta"} {
		var cnt int
		if err := svc.index.dbHandle().QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE chat_id = ?`, "c1").Scan(&cnt); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if cnt != 0 {
			t.Fatalf("%s still has %d rows for invalidated c1", table, cnt)
		}
	}
}

func TestChatSummaryColdReadsSkipItemCacheAndFTS(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	if err := svc.CreateChatRow(core.Chat{ID: "c1", Title: "c1", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	userID, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatUser, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetChatItemExec("c1", userID, "error", "host", 1, "boom"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatAssistant, Text: "assistant reply", ReplyTo: userID}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatAssistant, Text: "subagent note", Subagent: true, ReplyTo: userID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	itemsForExpected, err := svc.LoadChatItems("c1")
	if err != nil {
		t.Fatal(err)
	}
	wantPreview := core.ChatPreview(itemsForExpected)

	svc.mu.Lock()
	delete(svc.chats, "c1")
	svc.mu.Unlock()

	summary, ok := svc.ChatSummary("c1")
	if !ok {
		t.Fatal("ChatSummary returned ok=false")
	}
	if summary.Preview != wantPreview {
		t.Fatalf("Preview = %q, want %q", summary.Preview, wantPreview)
	}
	if summary.AssistantTurns != 1 {
		t.Fatalf("AssistantTurns = %d, want 1", summary.AssistantTurns)
	}
	if summary.LastExecError != "boom" {
		t.Fatalf("LastExecError = %q, want boom", summary.LastExecError)
	}

	svc.flushChatItemCache()
	if svc.index.HasChatItems("c1") {
		t.Fatal("ChatSummary populated chat_items/chat_fts cache for cold chat")
	}

	vv := doc.VV{svc.DeviceID(): 10}
	if err := svc.index.StoreChatItems("c1", itemsForExpected, vv); err != nil {
		t.Fatal(err)
	}
	var mapCount int
	if err := svc.index.dbHandle().QueryRow(`SELECT COUNT(*) FROM chat_fts_map WHERE chat_id = ?`, "c1").Scan(&mapCount); err != nil {
		t.Fatalf("query chat_fts_map: %v", err)
	}
	if mapCount == 0 {
		t.Fatal("expected chat_fts_map rows after StoreChatItems")
	}
	if err := svc.index.InvalidateChatItems("c1"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"chat_fts", "chat_fts_map"} {
		var cnt int
		if err := svc.index.dbHandle().QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE chat_id = ?`, "c1").Scan(&cnt); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if cnt != 0 {
			t.Fatalf("%s still has %d rows after InvalidateChatItems", table, cnt)
		}
	}
}

func TestChatExecCandidatesSkipsHostAuthoredColdChats(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	if err := svc.CreateChatRow(core.Chat{ID: "c1", Title: "c1", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem("c1", core.ChatItem{Kind: core.ChatUser, Text: "local msg"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	svc.mu.Lock()
	delete(svc.chats, "c1")
	svc.mu.Unlock()

	entry, ok := svc.index.ValidEntry(svc.store, "c1")
	if !ok || !entry.HasSummary {
		t.Fatalf("expected valid index entry with HasSummary, got ok=%v entry=%+v", ok, entry)
	}

	items, bound, err := svc.ChatExecCandidates("c1")
	if err != nil {
		t.Fatal(err)
	}
	if !bound || len(items) != 0 {
		t.Fatalf("ChatExecCandidates = bound=%v items=%+v, want bound=true empty", bound, items)
	}
	svc.mu.Lock()
	loaded := svc.chats["c1"] != nil
	svc.mu.Unlock()
	if loaded {
		t.Fatal("ChatExecCandidates loaded host-authored cold chat from disk")
	}

	op, err := doc.NewOp("chat-c1", "phone-dev", 1, doc.HLC{MS: time.Now().UnixMilli()}, "item.add", map[string]any{
		"id": "rem1", "kind": "user", "author": "phone-dev", "created_ms": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The sender stamps its deposit queued in the same batch; author
	// alone never admits a row to the executor.
	execOp, err := doc.NewOp("chat-c1", "phone-dev", 2, doc.HLC{MS: time.Now().UnixMilli()}, "item.exec", map[string]any{
		"item_id": "rem1", "state": "queued",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncApply("chat-c1", []doc.Op{op, execOp}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	svc.mu.Lock()
	delete(svc.chats, "c1")
	svc.mu.Unlock()

	items, bound, err = svc.ChatExecCandidates("c1")
	if err != nil {
		t.Fatal(err)
	}
	if !bound || len(items) != 1 || items[0].ItemID != "rem1" {
		t.Fatalf("ChatExecCandidates with remote item = bound=%v items=%+v", bound, items)
	}
}

func TestChatIndexMigratesLegacyUnmappedFTSAndPreservesIndex(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, chatIndexDBFileName))
	if err != nil {
		t.Fatal(err)
	}
	entryJSON, err := json.Marshal(ChatIndexEntry{VV: doc.VV{"dev1": 7}, MaxHLC: doc.HLC{MS: 42}})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE chat_index (chat_id TEXT PRIMARY KEY, entry TEXT NOT NULL)`,
		chatItemsDDL,
		chatTextDDL,
		chatFieldsDDL,
		`CREATE TABLE chat_item_meta (chat_id TEXT PRIMARY KEY, vv TEXT NOT NULL)`,
		`CREATE VIRTUAL TABLE chat_fts USING fts5(chat_id UNINDEXED, item_id UNINDEXED, text, role UNINDEXED, time_ms UNINDEXED, tokenize='trigram')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO chat_index (chat_id, entry) VALUES ('c1', ?)`, string(entryJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(chatItemsInsert,
		"c1", 0, "doc:i1", "i1", "user", "user", "",
		1000, nil, "", "", "", nil,
		0, 0, 0, 0, "", 0, 0, "", "", 0, "", "", 0, "", "", "",
	); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_item_meta (chat_id, vv) VALUES ('c1', '{"dev1":7}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_fts (chat_id, item_id, text, role, time_ms) VALUES ('c1', 'doc:i1', 'legacytext', 'user', 1000)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()

	if _, ok := idx.entries["c1"]; !ok {
		t.Fatal("chat_index entry c1 was lost during legacy FTS migration")
	}
	if idx.HasChatItems("c1") {
		t.Fatal("legacy unmapped cache row survived migration")
	}
	if hits, ok, _ := idx.SearchChatItems("legacytext", 10); ok || len(hits) > 0 {
		t.Fatalf("legacy unmapped FTS row survived migration: %+v", hits)
	}
	cols, err := sqliteTableColumns(idx.dbHandle(), "chat_fts_map")
	if err != nil || len(cols) != 2 {
		t.Fatalf("chat_fts_map columns = %+v, err=%v", cols, err)
	}

	vv := doc.VV{"dev1": 8}
	items := []core.ChatItem{{ID: "doc:i2", DocID: "i2", Kind: core.ChatUser, Text: fmt.Sprintf("migrated-search-token")}}
	if err := idx.StoreChatItems("c1", items, vv); err != nil {
		t.Fatal(err)
	}
	if hits, ok, err := idx.SearchChatItems("migrated-search-token", 10); err != nil || !ok || len(hits) != 1 {
		t.Fatalf("SearchChatItems after migration = hits=%+v ok=%v err=%v", hits, ok, err)
	}
	if err := idx.InvalidateChatItems("c1"); err != nil {
		t.Fatal(err)
	}
	if hits, ok, err := idx.SearchChatItems("migrated-search-token", 10); err != nil || ok || len(hits) != 0 {
		t.Fatalf("SearchChatItems after InvalidateChatItems = hits=%+v ok=%v err=%v", hits, ok, err)
	}
}
