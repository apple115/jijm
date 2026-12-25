package localstore

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func TestSyncVVUsesIndexForColdChats(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	chat := core.Chat{ID: "c1", Title: "cold", Created: 1000, Updated: 1000}
	if err := svc.CreateChatRow(chat); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if _, err := svc.AppendChatItem(chat.ID, core.ChatItem{Kind: core.ChatUser, Text: "hello"}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	devID := svc.DeviceID()
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenService(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	vv, err := reopened.SyncVV("chat-" + chat.ID)
	if err != nil {
		t.Fatalf("SyncVV: %v", err)
	}
	if vv[devID] == 0 {
		t.Fatalf("SyncVV = %v, want non-zero %s seq", vv, devID)
	}
	reopened.mu.Lock()
	loaded := reopened.chats[chat.ID] != nil
	reopened.mu.Unlock()
	if loaded {
		t.Fatalf("SyncVV loaded cold chat %s into memory, want index-only read", chat.ID)
	}
}

func TestChatItemsFTSSearch(t *testing.T) {
	dir := t.TempDir()
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	vv := doc.VV{"dev": 1}
	items := []core.ChatItem{{ID: "doc:i1", Kind: core.ChatUser, Text: "fix the login flow"}}
	if err := idx.StoreChatItems("c1", items, vv); err != nil {
		t.Fatal(err)
	}
	hits, ok, err := idx.SearchChatItems("login", 10)
	if err != nil || !ok || len(hits) != 1 || hits[0].ChatID != "c1" || hits[0].ItemID != "doc:i1" {
		t.Fatalf("hits = %+v, ok=%v, err=%v", hits, ok, err)
	}
	if err := idx.InvalidateChatItems("c1"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := idx.SearchChatItems("login", 10); ok {
		t.Fatal("an FTS hit survived invalidation")
	}
}

func TestChatItemsCacheIsBounded(t *testing.T) {
	dir := t.TempDir()
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	vv := doc.VV{"dev": 1}
	for i := 0; i < chatItemCacheMaxChats+1; i++ {
		items := []core.ChatItem{{ID: fmt.Sprintf("doc:i%d", i), Text: fmt.Sprintf("needle%d", i)}}
		if err := idx.StoreChatItems(fmt.Sprintf("c%03d", i), items, vv); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := idx.LoadChatItems("c000", vv); ok {
		t.Fatal("the oldest cache entry survived the bound")
	}
	if _, ok := idx.LoadChatItems(fmt.Sprintf("c%03d", chatItemCacheMaxChats), vv); !ok {
		t.Fatal("the newest cache entry was evicted")
	}
	if hits, ok, _ := idx.SearchChatItems("needle0", 10); ok {
		for _, hit := range hits {
			if hit.ChatID == "c000" {
				t.Fatal("an evicted chat survived in the FTS index")
			}
		}
	}
	if hits, ok, _ := idx.SearchChatItems(fmt.Sprintf("needle%d", chatItemCacheMaxChats), 10); !ok || len(hits) == 0 {
		t.Fatal("the newest chat is missing from the FTS index")
	}
}

func TestChatItemsCacheWriteIsOffTheLoadPath(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	chatID := "cache3"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	svc.mu.Lock()
	real := svc.storeChatItemCache
	var once sync.Once
	svc.chatItemCache = func(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error {
		once.Do(func() { close(started) })
		<-release
		return real(chatID, items, vv, gen)
	}
	svc.mu.Unlock()
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	loaded := make(chan struct{})
	go func() {
		defer close(loaded)
		if _, err := svc.LoadChatItems(chatID); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-loaded:
	case <-time.After(2 * time.Second):
		t.Fatal("a cold load waited for the cache write")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the cache write never started")
	}
	close(release)
	svc.flushChatItemCache()
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	if _, err := svc.LoadChatItems(chatID); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	loadedAgain := svc.chats[chatID] != nil
	svc.mu.Unlock()
	if loadedAgain {
		t.Fatal("the flushed cache write was not served")
	}
}

func TestChatItemsCacheDropsWriteAfterInvalidate(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	chatID := "cache4"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "oldonly"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	started := make(chan struct{})
	release := make(chan struct{})
	svc.mu.Lock()
	real := svc.storeChatItemCache
	var once sync.Once
	svc.chatItemCache = func(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error {
		once.Do(func() { close(started) })
		<-release
		return real(chatID, items, vv, gen)
	}
	svc.mu.Unlock()
	loaded := make(chan struct{})
	go func() {
		defer close(loaded)
		if _, err := svc.LoadChatItems(chatID); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the cache write never started")
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "newonly"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-loaded
	svc.flushChatItemCache()
	if hits, ok, _ := svc.index.SearchChatItems("oldonly", 10); ok {
		for _, hit := range hits {
			if hit.ChatID == chatID {
				t.Fatal("a cache write from before the invalidation re-added stale rows")
			}
		}
	}
}

func TestChatItemsCacheClearsAWriteRacingInvalidation(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	chatID := "cache5"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "racing"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.chatItemsCommitted = func() { svc.index.bumpChatItemsGeneration(chatID) }
	svc.mu.Unlock()
	if _, err := svc.LoadChatItems(chatID); err != nil {
		t.Fatal(err)
	}
	svc.flushChatItemCache()
	if svc.index.HasChatItems(chatID) {
		t.Fatal("a write that raced an invalidation survived")
	}
}

func TestChatItemsCacheOwnsItsRows(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	chatID := "cache6"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatTool, ToolName: "Bash", ToolDetail: "original"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, chatID)
	started := make(chan struct{})
	release := make(chan struct{})
	real := svc.storeChatItemCache
	var once sync.Once
	svc.chatItemCache = func(chatID string, items []core.ChatItem, vv doc.VV, gen uint64) error {
		once.Do(func() { close(started) })
		<-release
		return real(chatID, items, vv, gen)
	}
	svc.mu.Unlock()
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the cache write never started")
	}
	for i := range items {
		items[i].ToolDetail = "ui-mutated"
		items[i].Files = append(items[i].Files, core.ChatFileRef{Path: "note.txt"})
	}
	close(release)
	svc.flushChatItemCache()
	chat, err := svc.ChatDoc(chatID)
	if err != nil {
		t.Fatal(err)
	}
	vv := chat.VV
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	cached, ok := svc.index.LoadChatItems(chatID, vv)
	if !ok || len(cached) == 0 {
		t.Fatal("the cache row set is missing")
	}
	for _, item := range cached {
		if item.ToolDetail == "ui-mutated" {
			t.Fatal("the cache stored rows mutated after the load")
		}
		for _, file := range item.Files {
			if file.Path == "note.txt" {
				t.Fatal("the cache stored files appended after the load")
			}
		}
	}
}

func TestChatIndexEmptyRowsAreAMiss(t *testing.T) {
	dir := t.TempDir()
	idx := LoadChatIndex(dir)
	defer func() { _ = idx.Close() }()
	vv := doc.VV{"dev": 1}
	if err := idx.StoreChatItems("c1", []core.ChatItem{{ID: "doc:i1", Text: "hello"}}, vv); err != nil {
		t.Fatal(err)
	}
	if _, err := idx.dbHandle().Exec(`DELETE FROM chat_items WHERE chat_id = ?`, "c1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := idx.LoadChatItems("c1", vv); ok {
		t.Fatal("a meta row with zero item rows was served as a cache hit")
	}
}

func TestChatItemsCacheCloseWaitsForInFlightStore(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	chatID := "cache7"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "closing"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, chatID)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	svc.chatItemCache = func(string, []core.ChatItem, doc.VV, uint64) error {
		once.Do(func() { close(started) })
		<-release
		return nil
	}
	svc.mu.Unlock()
	if _, err := svc.LoadChatItems(chatID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the cache write never started")
	}
	closed := make(chan struct{})
	go func() {
		_ = svc.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while a store was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return after the store finished")
	}
}

func TestChatItemsCacheCloseDropsQueuedJobs(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	chatID := "cache8"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "queued"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	calls := 0
	svc.mu.Lock()
	svc.chatItemCache = func(string, []core.ChatItem, doc.VV, uint64) error {
		mu.Lock()
		calls++
		mu.Unlock()
		once.Do(func() { close(started) })
		<-release
		return nil
	}
	svc.mu.Unlock()
	for i := 0; i < 32; i++ {
		svc.mu.Lock()
		delete(svc.chats, chatID)
		svc.mu.Unlock()
		if _, err := svc.LoadChatItems(chatID); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the cache write never started")
	}
	closed := make(chan struct{})
	go func() {
		_ = svc.Close()
		close(closed)
	}()
	deadline := time.Now().Add(time.Second)
	for {
		svc.mu.Lock()
		stopping := svc.closed
		svc.mu.Unlock()
		if stopping || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 1 {
		t.Fatalf("queued jobs ran after stop: calls=%d, want 1", got)
	}
}

func TestChatItemsCacheServesColdChats(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	chatID := "cache1"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	items, err := svc.LoadChatItems(chatID)
	if err != nil || len(items) != 1 || items[0].Text != "hello" {
		t.Fatalf("first load = %+v, %v", items, err)
	}
	svc.flushChatItemCache()
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	items, err = svc.LoadChatItems(chatID)
	if err != nil || len(items) != 1 || items[0].Text != "hello" {
		t.Fatalf("cached load = %+v, %v", items, err)
	}
	svc.mu.Lock()
	loaded := svc.chats[chatID] != nil
	svc.mu.Unlock()
	if loaded {
		t.Fatal("a cold chat was materialized instead of served from the cache")
	}
}

func TestChatItemsCacheInvalidatedOnAppend(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	chatID := "cache2"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "cache", Created: 1000, Updated: 1000}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	if _, err := svc.LoadChatItems(chatID); err != nil {
		t.Fatal(err)
	}
	svc.flushChatItemCache()
	if _, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "second"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.chats, chatID)
	svc.mu.Unlock()
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range items {
		if item.Text == "second" {
			found = true
		}
	}
	if !found {
		t.Fatalf("items = %+v, want the appended row", items)
	}
}

func TestLoadChatItemsGroupsRepliesUnderOwningUserTurn(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer svc.Close()

	chatID := "turn1"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "agent", Created: 1000, Updated: 1000}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}

	makeAdd := func(device string, seq uint64, ms int64, id, kind string) doc.Op {
		op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, "item.add", map[string]any{
			"id": id, "kind": kind, "author": device, "created_ms": ms,
		})
		if err != nil {
			t.Fatalf("NewOp item.add %s: %v", id, err)
		}
		return op
	}
	makeText := func(device string, seq uint64, ms int64, id, text string) doc.Op {
		op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, "item.text", map[string]any{
			"id": id, "device": device, "seq": uint64(1), "hlc": doc.HLC{MS: ms}, "text": text,
		})
		if err != nil {
			t.Fatalf("NewOp item.text %s: %v", id, err)
		}
		return op
	}
	makeReplyTo := func(device string, seq uint64, ms int64, id, replyTo string) doc.Op {
		op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, "item.field", map[string]any{
			"id": id, "field": "reply_to", "value": replyTo,
		})
		if err != nil {
			t.Fatalf("NewOp item.field %s: %v", id, err)
		}
		return op
	}

	macOps := []doc.Op{
		makeAdd("mac", 1, 1000, "m1", "user"),
		makeText("mac", 2, 1000, "m1", "first question"),
		makeAdd("mac", 3, 1003, "m2", "user"),
		makeText("mac", 4, 1003, "m2", "second question"),
	}
	hostOps := []doc.Op{
		makeAdd("host", 1, 1001, "t1", "tool"),
		makeReplyTo("host", 2, 1001, "t1", "m1"),
		makeAdd("host", 3, 1005, "t2", "tool"),
		makeReplyTo("host", 4, 1005, "t2", "m1"),
		makeAdd("host", 5, 1008, "r1", "assistant"),
		makeText("host", 6, 1008, "r1", "first answer"),
		makeReplyTo("host", 7, 1008, "r1", "m1"),
		makeAdd("host", 8, 1010, "r2", "assistant"),
		makeText("host", 9, 1010, "r2", "second answer"),
		makeReplyTo("host", 10, 1010, "r2", "m2"),
	}

	if err := svc.SyncApply("chat-"+chatID, macOps); err != nil {
		t.Fatalf("SyncApply mac: %v", err)
	}
	if err := svc.SyncApply("chat-"+chatID, hostOps); err != nil {
		t.Fatalf("SyncApply host: %v", err)
	}

	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	wantIDs := []string{"m1", "t1", "t2", "r1", "m2", "r2"}
	if len(items) != len(wantIDs) {
		t.Fatalf("len(items) = %d, want %d", len(items), len(wantIDs))
	}
	for i, want := range wantIDs {
		if items[i].DocID != want {
			got := make([]string, len(items))
			for j, it := range items {
				got[j] = it.DocID
			}
			t.Fatalf("LoadChatItems order = %v, want %v", got, wantIDs)
		}
	}
	if items[1].ReplyTo != "m1" || items[5].ReplyTo != "m2" {
		t.Fatalf("ReplyTo fields not preserved: t1=%q r2=%q", items[1].ReplyTo, items[5].ReplyTo)
	}
}

func TestLoadChatItemsPreservesLegacyOrderWithoutReplyTo(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer svc.Close()

	chatID := "legacy"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "legacy", Created: 1000, Updated: 1000}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	id1, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "u1", Time: time.UnixMilli(1000)})
	if err != nil {
		t.Fatalf("AppendChatItem u1: %v", err)
	}
	id2, err := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatAssistant, Text: "a1", Time: time.UnixMilli(1001)})
	if err != nil {
		t.Fatalf("AppendChatItem a1: %v", err)
	}
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 2 || items[0].DocID != id1 || items[1].DocID != id2 {
		t.Fatalf("legacy order mismatch: got %+v", items)
	}
}

func TestLoadChatItemsKeepsRestartNoticeInsideInterruptedTurn(t *testing.T) {
	dir := t.TempDir()
	svc, err := OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	defer svc.Close()

	chatID := "restart-notice-order"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "restart", Created: 1000, Updated: 1000}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	u1, _ := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "u1", Time: time.UnixMilli(1000)})
	t1, _ := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatTool, ToolName: "Read", ReplyTo: u1, Time: time.UnixMilli(1001)})
	n1, _ := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatNotice, Text: "宿主已重启，正在自动继续执行上一轮任务", Time: time.UnixMilli(1002)})
	t2, _ := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatTool, ToolName: "Edit", ReplyTo: u1, Time: time.UnixMilli(1003)})
	a1, _ := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatAssistant, Text: "done", ReplyTo: u1, Time: time.UnixMilli(1004)})
	u2, _ := svc.AppendChatItem(chatID, core.ChatItem{Kind: core.ChatUser, Text: "u2", Time: time.UnixMilli(1005)})

	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	want := []string{u1, t1, n1, t2, a1, u2}
	if len(items) != len(want) {
		t.Fatalf("len(items) = %d, want %d", len(items), len(want))
	}
	for i, w := range want {
		if items[i].DocID != w {
			t.Fatalf("items[%d].DocID = %q, want %q", i, items[i].DocID, w)
		}
	}
}
