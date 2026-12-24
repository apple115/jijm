package app

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
)

var errLocalHostDownForQueueTest = errors.New("local host unreachable")

// queueFakeDocs is a localDocsAPI that fails every write while down
// (the local host process is unreachable) and delegates to a real
// document service while up. Only the two writes persistChatItem and
// the replay use are overridden; the embedded interface stays nil.
type queueFakeDocs struct {
	localDocsAPI
	svc *localDocsService

	mu      sync.Mutex
	up      bool
	creates []string
	appends []core.ChatItem
}

func (f *queueFakeDocs) CreateChatRow(chat core.Chat) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.up {
		return errLocalHostDownForQueueTest
	}
	f.creates = append(f.creates, chat.ID)
	return f.svc.CreateChatRow(chat)
}

func (f *queueFakeDocs) AppendChatItem(chatID string, item core.ChatItem) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.up {
		return "", errLocalHostDownForQueueTest
	}
	f.appends = append(f.appends, item)
	return f.svc.AppendChatItem(chatID, item)
}

func (f *queueFakeDocs) setUp(up bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.up = up
}

func (f *queueFakeDocs) applied() ([]string, []core.ChatItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.creates...), append([]core.ChatItem(nil), f.appends...)
}

const queueTestChatID = "9f8e7d6c"

func newLocalWriteQueueHarness(t *testing.T, up bool) (*App, *queueFakeDocs, *localDocsService, *chatState, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JIJM_GUI_CACHE", dir)
	svc, err := openLocalDocs(filepath.Join(dir, "docs"))
	if err != nil {
		t.Fatalf("openLocalDocs: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	fake := &queueFakeDocs{svc: svc, up: up}
	a := &App{}
	a.localDocs = fake
	c := &chatState{meta: Chat{
		ID:      queueTestChatID,
		Title:   "queue chat",
		Created: 1762764000,
		Updated: 1762764000000,
		HostID:  "0123456789abcdef",
	}}
	return a, fake, svc, c, dir
}

func queueTestItem() ChatItem {
	return ChatItem{
		ID:   "msg:1",
		Kind: ChatUser,
		Text: "hello queued world",
		Time: time.UnixMilli(1762764001000),
	}
}

func readQueueEntries(t *testing.T, q *localWriteQueue) []queuedLine {
	t.Helper()
	entries, tail, err := q.snapshot()
	if err != nil {
		t.Fatalf("queue snapshot: %v", err)
	}
	if len(tail) != 0 {
		t.Fatalf("queue tail = %v, want none", tail)
	}
	return entries
}

// a. Failing store: persist returns the preassigned doc id as success
// (no global notify), the queue file holds create then append in
// order, and a fresh queue instance over the same dir (a restart)
// still sees both entries.
func TestPersistChatItemQueuesWhenLocalHostUnreachable(t *testing.T) {
	a, fake, _, c, dir := newLocalWriteQueueHarness(t, false)

	docID := a.persistChatItem(c, queueTestItem())
	if docID == "" || !isLocalHexID(docID) {
		t.Fatalf("persistChatItem docID = %q, want a 16-hex id", docID)
	}
	if len(a.notices) != 0 {
		t.Fatalf("notices = %v, want none on the queued path", a.notices)
	}
	if creates, appends := fake.applied(); len(creates) != 0 || len(appends) != 0 {
		t.Fatalf("store saw creates=%v appends=%v while down, want none", creates, appends)
	}

	entries := readQueueEntries(t, a.localWriteQueue())
	if len(entries) != 2 {
		t.Fatalf("queue entries = %d, want create+append", len(entries))
	}
	if entries[0].entry.Op != localWriteOpCreateChatRow || entries[0].entry.Chat.ID != queueTestChatID {
		t.Fatalf("entry 0 = %+v, want create_chat_row for %s", entries[0].entry, queueTestChatID)
	}
	if entries[1].entry.Op != localWriteOpAppendChatItem ||
		entries[1].entry.ChatID != queueTestChatID ||
		entries[1].entry.Item.DocID != docID ||
		entries[1].entry.Item.Text != "hello queued world" {
		t.Fatalf("entry 1 = %+v, want append of docID %s", entries[1].entry, docID)
	}
	if entries[0].entry.QueuedAtMS == 0 || entries[1].entry.QueuedAtMS == 0 {
		t.Fatalf("queued_at_ms missing: %+v", entries)
	}

	// Restart: a brand-new queue instance over the same directory.
	restarted := &localWriteQueue{dir: dir}
	again := readQueueEntries(t, restarted)
	if len(again) != 2 || again[0].entry.Op != localWriteOpCreateChatRow ||
		again[1].entry.Op != localWriteOpAppendChatItem || again[1].entry.Item.DocID != docID {
		t.Fatalf("after restart entries = %+v, want the same 2 in order", again)
	}
}

// b. Replay: once the store succeeds, the background loop applies the
// entries exactly once in order and the queue file is gone.
func TestLocalWriteQueueReplayAppliesInOrderOnceDownStoreRecovers(t *testing.T) {
	a, fake, svc, c, dir := newLocalWriteQueueHarness(t, false)

	docID := a.persistChatItem(c, queueTestItem())
	if docID == "" {
		t.Fatal("persistChatItem returned empty docID while down")
	}

	fake.setUp(true)
	queuePath := filepath.Join(dir, localWriteQueueFile)
	deadline := time.Now().Add(9 * time.Second)
	for {
		creates, appends := fake.applied()
		if _, err := os.Stat(queuePath); errors.Is(err, os.ErrNotExist) &&
			len(creates) == 1 && len(appends) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("replay never drained: creates=%v appends=%d queueErr=%v",
				creates, len(appends), statErr(queuePath))
		}
		time.Sleep(25 * time.Millisecond)
	}

	creates, appends := fake.applied()
	if creates[0] != queueTestChatID {
		t.Fatalf("creates = %v, want [%s]", creates, queueTestChatID)
	}
	if appends[0].DocID != docID || appends[0].Text != "hello queued world" {
		t.Fatalf("append = %+v, want docID %s", appends[0], docID)
	}
	items, err := svc.LoadChatItems(queueTestChatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 1 || items[0].DocID != docID || items[0].Text != "hello queued world" {
		t.Fatalf("stored items = %+v, want exactly the queued row", items)
	}
	if !a.flushLocalWriteQueueOnce() {
		t.Fatal("queue not drained after replay")
	}
}

func statErr(path string) error {
	_, err := os.Stat(path)
	return err
}

// c. Crash between apply and dequeue: the entry is still in the file
// after the store already applied it, so the replay applies it a
// second time. Against the real host document service that is safe:
// CreateChatRow is a no-op for an existing row and the document core
// dedups item.add by id and item.text by (device, seq), so the row
// still appears exactly once with its text intact. (The projection
// fallback's AppendChatItem is not idempotent — it appends
// unconditionally — but queued entries only arise on proxy RPC
// failure, where the replay target is the host service.)
func TestLocalWriteQueueReplayAfterCrashMidApplyStaysIdempotent(t *testing.T) {
	a, fake, svc, c, _ := newLocalWriteQueueHarness(t, false)

	docID := a.persistChatItem(c, queueTestItem())
	if docID == "" {
		t.Fatal("persistChatItem returned empty docID while down")
	}
	entries := readQueueEntries(t, a.localWriteQueue())
	if len(entries) != 2 {
		t.Fatalf("queue entries = %d, want 2", len(entries))
	}

	// Simulate apply-then-crash-before-dequeue: apply both entries
	// directly to the backing store, leaving the queue file intact.
	// The fake stays down until after the count assertion so the
	// background replay loop cannot dequeue underneath the test.
	if err := svc.CreateChatRow(entries[0].entry.Chat); err != nil {
		t.Fatalf("pre-apply CreateChatRow: %v", err)
	}
	if _, err := svc.AppendChatItem(queueTestChatID, entries[1].entry.Item); err != nil {
		t.Fatalf("pre-apply AppendChatItem: %v", err)
	}
	if left := readQueueEntries(t, a.localWriteQueue()); len(left) != 2 {
		t.Fatalf("queue entries after simulated crash = %d, want still 2", len(left))
	}
	fake.setUp(true)

	if !a.flushLocalWriteQueueOnce() {
		t.Fatal("replay did not drain")
	}
	items, err := svc.LoadChatItems(queueTestChatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("stored items = %d (%+v), want exactly 1 after double apply", len(items), items)
	}
	if items[0].DocID != docID || items[0].Text != "hello queued world" {
		t.Fatalf("stored item = %+v, want docID %s with the original text once", items[0], docID)
	}
}

// d. Happy path unchanged: a succeeding store takes the write
// directly and no queue file is created.
func TestPersistChatItemHappyPathCreatesNoQueueFile(t *testing.T) {
	a, fake, svc, c, dir := newLocalWriteQueueHarness(t, true)

	docID := a.persistChatItem(c, queueTestItem())
	if docID == "" {
		t.Fatal("persistChatItem returned empty docID on the happy path")
	}
	if len(a.notices) != 0 {
		t.Fatalf("notices = %v, want none", a.notices)
	}
	if _, err := os.Stat(filepath.Join(dir, localWriteQueueFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("queue file exists on the happy path (stat err = %v)", err)
	}
	items, err := svc.LoadChatItems(queueTestChatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 1 || items[0].DocID != docID || items[0].Text != "hello queued world" {
		t.Fatalf("stored items = %+v, want the written row", items)
	}
	if creates, appends := fake.applied(); len(creates) != 1 || len(appends) != 1 {
		t.Fatalf("creates=%v appends=%d, want 1+1", creates, len(appends))
	}
}
