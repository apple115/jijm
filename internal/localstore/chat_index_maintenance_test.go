package localstore

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func maintenanceItems(prefix string, n int) []core.ChatItem {
	items := make([]core.ChatItem, n)
	for i := range items {
		items[i] = core.ChatItem{
			ID:    prefix + "-item",
			DocID: prefix + "-item",
			Kind:  core.ChatUser,
			Text:  prefix + " body text for indexing and search",
			Time:  time.UnixMilli(1700000000000),
		}
	}
	for i := range items {
		items[i].ID = prefix + "-item-" + itoa(i)
		items[i].DocID = items[i].ID
	}
	return items
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestStoreChatItemsSkipsUnchangedVV(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Application Support", "jijm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()

	vv1 := doc.VV{"dev1": 1}
	if err := idx.StoreChatItems("c1", maintenanceItems("alpha", 3), vv1); err != nil {
		t.Fatal(err)
	}
	db := idx.dbHandle()
	if _, err := db.Exec(`INSERT INTO chat_items (chat_id, position, item_id, kind) VALUES ('c1', 99, 'sentinel', 'user')`); err != nil {
		t.Fatal(err)
	}
	if err := idx.StoreChatItems("c1", maintenanceItems("beta", 3), vv1); err != nil {
		t.Fatal(err)
	}
	var sentinel int
	if err := db.QueryRow(`SELECT count(*) FROM chat_items WHERE chat_id='c1' AND item_id='sentinel'`).Scan(&sentinel); err != nil {
		t.Fatal(err)
	}
	if sentinel != 1 {
		t.Fatalf("unchanged VV store rewrote chat rows (sentinel rows = %d, want 1)", sentinel)
	}

	vv2 := doc.VV{"dev1": 2}
	if err := idx.StoreChatItems("c1", maintenanceItems("beta", 3), vv2); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM chat_items WHERE chat_id='c1' AND item_id='sentinel'`).Scan(&sentinel); err != nil {
		t.Fatal(err)
	}
	if sentinel != 0 {
		t.Fatalf("changed VV store kept stale rows (sentinel rows = %d, want 0)", sentinel)
	}
	got, ok := idx.LoadChatItems("c1", vv2)
	if !ok || len(got) != 3 {
		t.Fatalf("LoadChatItems after changed VV: ok=%v n=%d, want 3 items", ok, len(got))
	}
}

func TestChatIndexNewDBUsesIncrementalAutoVacuum(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Application Support", "jijm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	var mode int
	if err := idx.dbHandle().QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != 2 {
		t.Fatalf("auto_vacuum = %d, want 2 (INCREMENTAL)", mode)
	}
}

func TestChatIndexMaintenanceReclaimsDeletedSpace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Application Support", "jijm")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()

	chatIDs := []string{"keep", "drop1", "drop2", "drop3", "drop4", "drop5"}
	for round := uint64(1); round <= 8; round++ {
		for _, id := range chatIDs {
			items := maintenanceItems("round"+itoa(int(round))+"-"+id, 120)
			for i := range items {
				items[i].Text += " needle-maintenance-mark " + strings.Repeat("padding ", 24)
			}
			if err := idx.StoreChatItems(id, items, doc.VV{"dev1": round}); err != nil {
				t.Fatal(err)
			}
		}
	}
	db := idx.dbHandle()
	for _, id := range chatIDs[1:] {
		for _, stmt := range []string{
			`DELETE FROM chat_fts WHERE rowid IN (SELECT fts_rowid FROM chat_fts_map WHERE chat_id = '` + id + `')`,
			`DELETE FROM chat_fts_map WHERE chat_id = '` + id + `'`,
			`DELETE FROM chat_items WHERE chat_id = '` + id + `'`,
			`DELETE FROM chat_text WHERE chat_id = '` + id + `'`,
			`DELETE FROM chat_fields WHERE chat_id = '` + id + `'`,
			`DELETE FROM chat_item_meta WHERE chat_id = '` + id + `'`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	dbPath := filepath.Join(dir, chatIndexDBFileName)
	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var freelistBefore int
	if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&freelistBefore); err != nil {
		t.Fatal(err)
	}

	if !idx.needsMaintenance() {
		t.Fatal("needsMaintenance = false before Maintenance, want true for churned db")
	}
	if err := idx.Maintenance(); err != nil {
		t.Fatal(err)
	}

	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var freelistAfter, autoVacuum int
	if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&freelistAfter); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
		t.Fatal(err)
	}
	t.Logf("index db size: before=%.2fMB (freelist %d pages) after=%.2fMB (freelist %d pages)",
		float64(beforeInfo.Size())/1048576, freelistBefore,
		float64(afterInfo.Size())/1048576, freelistAfter)
	if freelistAfter != 0 {
		t.Fatalf("freelist_count after Maintenance = %d, want 0", freelistAfter)
	}
	if afterInfo.Size() >= beforeInfo.Size() {
		t.Fatalf("index db did not shrink: before=%d after=%d", beforeInfo.Size(), afterInfo.Size())
	}
	if autoVacuum != 2 {
		t.Fatalf("auto_vacuum after Maintenance = %d, want 2 (INCREMENTAL)", autoVacuum)
	}
	if idx.needsMaintenance() {
		t.Fatal("needsMaintenance = true after Maintenance, want false")
	}
	got, ok := idx.LoadChatItems("keep", doc.VV{"dev1": 8})
	if !ok || len(got) != 120 {
		t.Fatalf("LoadChatItems(keep) after Maintenance: ok=%v n=%d, want 120", ok, len(got))
	}
	hits, ok, err := idx.SearchChatItems("needle-maintenance-mark", 5)
	if err != nil || !ok || len(hits) == 0 {
		t.Fatalf("SearchChatItems after Maintenance: ok=%v hits=%d err=%v", ok, len(hits), err)
	}
}

type gatedCacheStore struct {
	gate    chan struct{}
	entered chan struct{}
	calls   atomic.Int32
}

func (g *gatedCacheStore) store(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error {
	g.calls.Add(1)
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.gate
	return nil
}

func TestChatItemCacheDrainCoalescesQueuedStores(t *testing.T) {
	svc, err := OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	gated := &gatedCacheStore{gate: make(chan struct{}), entered: make(chan struct{}, 8)}
	svc.mu.Lock()
	svc.chatItemCache = gated.store
	svc.mu.Unlock()

	items := []core.ChatItem{{ID: "i1", DocID: "i1", Kind: core.ChatUser, Text: "x"}}
	svc.queueChatItemCache("c1", items, doc.VV{"dev1": 1})
	select {
	case <-gated.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first cache store never started")
	}
	for seq := uint64(2); seq <= 6; seq++ {
		svc.queueChatItemCache("c1", items, doc.VV{"dev1": seq})
	}
	time.Sleep(100 * time.Millisecond)
	close(gated.gate)
	svc.flushChatItemCache()
	if got := gated.calls.Load(); got != 2 {
		t.Fatalf("cache store calls = %d, want 2 (first plus latest coalesced)", got)
	}
}
