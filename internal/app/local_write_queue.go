package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
)

// Durable local write queue (desktop GUI).
//
// When the local host process is unreachable, a.localDocs is a proxy
// whose RPCs fail, and a chat write that only lived in memory was lost
// on restart. persistChatItem therefore appends the failed write to a
// local append-only JSONL file (fsync per entry) and reports success
// with the preassigned document id; a background loop replays the file
// through a.localDocs in order once the host answers. The queue is
// deliberately standalone: it does not reuse the projection store, so
// it survives that store's retirement.
//
// Replay safety: an entry leaves the file only after its apply call
// succeeds, so a crash between apply and dequeue replays the entry.
// That replay is safe against the host document service
// (internal/localstore): CreateChatRow is a no-op when the row exists,
// and AppendChatItem with a preset DocID re-emits ops the document
// core dedups by item id (item.add), (device, seq) (item.text) and
// blob id (item.blob), with LWW fields/exec carrying the same values.
// The projection fallback's AppendChatItem is NOT idempotent (it
// appends unconditionally and ignores DocID), but queue entries only
// arise when the proxy RPC fails, so the replay target in practice is
// the host service.
//
// Out of scope: SetChatItemText/SetChatItemFields during an outage are
// not queued here. Delete/archive already have durable pending queues
// in the projection layer.
const localWriteQueueFile = "local-write-queue.jsonl"

const (
	localWriteOpCreateChatRow  = "create_chat_row"
	localWriteOpAppendChatItem = "append_chat_item"
	localWriteOpRemoveChat     = "remove_chat"
)

// localWriteQueueEntry is one queued write. Chat carries the row for
// create_chat_row; Item (with its preassigned DocID) for append_chat_item.
type localWriteQueueEntry struct {
	Op         string        `json:"op"`
	ChatID     string        `json:"chat_id"`
	Chat       core.Chat     `json:"chat,omitempty"`
	Item       core.ChatItem `json:"item,omitempty"`
	QueuedAtMS int64         `json:"queued_at_ms"`
}

// localWriteQueue is the JSONL file plus the mutex serializing its
// readers and writers within this process.
type localWriteQueue struct {
	dir string
	mu  sync.Mutex

	// inbox hands append batches to the writer goroutine, which owns
	// every fsync: enqueue (called on the UI thread) marshals and
	// waits for the writer's ack, so entries are durable before it
	// returns without the UI thread ever calling Sync itself.
	inbox      chan localWriteBatch
	writerOnce sync.Once
}

type localWriteBatch struct {
	lines [][]byte
	ack   chan error
}

func (q *localWriteQueue) path() string { return filepath.Join(q.dir, localWriteQueueFile) }

// Per-App queue instances and replay guards. App lives in app.go, which
// this queue must not grow fields in, so both ride package-level maps
// keyed by the App pointer (one App per process in practice).
var (
	localWriteQueues      sync.Map // *App -> *localWriteQueue
	localWriteQueueStarts sync.Map // *App -> struct{}
)

func (a *App) localWriteQueue() *localWriteQueue {
	if a == nil {
		return nil
	}
	dir := a.docsDir()
	if dir == "" {
		return nil
	}
	if v, ok := localWriteQueues.Load(a); ok {
		return v.(*localWriteQueue)
	}
	q := &localWriteQueue{dir: dir}
	actual, _ := localWriteQueues.LoadOrStore(a, q)
	return actual.(*localWriteQueue)
}

// enqueue appends entries durably: the writer goroutine writes and
// fsyncs each line before acking, so a crash can at worst leave a
// torn final line, which loading preserves verbatim instead of
// applying (see snapshot).
func (q *localWriteQueue) enqueue(entries ...localWriteQueueEntry) error {
	lines := make([][]byte, 0, len(entries))
	for _, entry := range entries {
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(entry); err != nil {
			return err
		}
		lines = append(lines, bytes.TrimRight(buf.Bytes(), "\n"))
	}
	q.writerOnce.Do(func() {
		q.inbox = make(chan localWriteBatch, 16)
		go q.runWriter()
	})
	batch := localWriteBatch{lines: lines, ack: make(chan error, 1)}
	q.inbox <- batch
	return <-batch.ack
}

// runWriter is the queue's only appender: it writes each batch and
// fsyncs per line, acking the result to the waiting enqueue caller.
func (q *localWriteQueue) runWriter() {
	for batch := range q.inbox {
		batch.ack <- q.appendLines(batch.lines)
	}
}

func (q *localWriteQueue) appendLines(lines [][]byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if err := os.MkdirAll(q.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(q.path(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	for _, line := range lines {
		if _, err := f.Write(append(line, '\n')); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
	}
	return f.Close()
}

type queuedLine struct {
	entry localWriteQueueEntry
	raw   string
}

// snapshot parses the queue file. The first unparseable line (a torn
// tail from a crash mid-append) and everything after it come back as
// raw tail lines: never applied, never silently dropped — rewrites
// carry them along verbatim.
func (q *localWriteQueue) snapshot() ([]queuedLine, []string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.snapshotLocked()
}

func (q *localWriteQueue) snapshotLocked() ([]queuedLine, []string, error) {
	lines, err := q.readLinesLocked()
	if err != nil {
		return nil, nil, err
	}
	var (
		entries []queuedLine
		tail    []string
	)
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry localWriteQueueEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			tail = append(tail, lines[i:]...)
			break
		}
		entries = append(entries, queuedLine{entry: entry, raw: line})
	}
	return entries, tail, nil
}

func (q *localWriteQueue) readLinesLocked() ([]string, error) {
	data, err := os.ReadFile(q.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines, nil
}

func (q *localWriteQueue) isEmptyLocked() bool {
	entries, tail, err := q.snapshotLocked()
	return err == nil && len(entries) == 0 && len(tail) == 0
}

// dequeueRaw removes the first occurrence of raw from the file. It runs
// only after the entry's apply succeeded.
func (q *localWriteQueue) dequeueRaw(raw string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	lines, err := q.readLinesLocked()
	if err != nil {
		return
	}
	for i, line := range lines {
		if line == raw {
			lines = append(lines[:i], lines[i+1:]...)
			break
		}
	}
	_ = q.rewriteLocked(lines)
}

// rewriteLocked replaces the queue file with lines: a synced temp file
// renamed over the original, so a crash leaves either the old or the
// new queue, never a half-written one. An empty queue removes the file.
func (q *localWriteQueue) rewriteLocked(lines []string) error {
	path := q.path()
	if len(lines) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		syncDirBestEffort(q.dir)
		return nil
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	syncDirBestEffort(q.dir)
	return nil
}

func syncDirBestEffort(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func applyLocalWriteEntry(store localDocsAPI, entry localWriteQueueEntry) error {
	switch entry.Op {
	case localWriteOpCreateChatRow:
		return store.CreateChatRow(entry.Chat)
	case localWriteOpAppendChatItem:
		_, err := store.AppendChatItem(entry.ChatID, entry.Item)
		return err
	case localWriteOpRemoveChat:
		return store.RemoveChat(entry.ChatID)
	default:
		return fmt.Errorf("local write queue: unknown op %q", entry.Op)
	}
}

// flush applies queued entries in file order through store, removing
// each entry only after its apply succeeds. It reports whether the
// queue drained. Entries appended while a flush runs are picked up by
// the caller's next pass (the snapshot is taken up front).
func (q *localWriteQueue) flush(store localDocsAPI) bool {
	entries, tail, err := q.snapshot()
	if err != nil {
		return false
	}
	if len(entries) == 0 {
		return len(tail) == 0
	}
	if store == nil {
		return false
	}
	for _, line := range entries {
		if err := applyLocalWriteEntry(store, line.entry); err != nil {
			return false
		}
		q.dequeueRaw(line.raw)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.isEmptyLocked()
}

// enqueueFailedChatWrites durably queues the writes persistChatItem
// just saw fail: the chat row first when includeCreateRow is set, then
// the item append. It reports false when queueing is impossible (no
// queue directory, empty chat id, or a disk error); the caller then
// keeps the old notify-and-drop behavior rather than claiming success
// for a row that exists nowhere durable.
func (a *App) enqueueFailedChatWrites(c *chatState, item ChatItem, includeCreateRow bool) bool {
	if a == nil || c == nil || c.meta.ID == "" {
		return false
	}
	q := a.localWriteQueue()
	if q == nil {
		return false
	}
	now := time.Now().UnixMilli()
	entries := make([]localWriteQueueEntry, 0, 2)
	if includeCreateRow {
		entries = append(entries, localWriteQueueEntry{
			Op:         localWriteOpCreateChatRow,
			ChatID:     c.meta.ID,
			Chat:       c.meta,
			QueuedAtMS: now,
		})
	}
	entries = append(entries, localWriteQueueEntry{
		Op:     localWriteOpAppendChatItem,
		ChatID: c.meta.ID,
		// GUI-memory fields (image Source, question draft) never reach
		// the file; the document write would clear them anyway.
		Item:       localHostDocAppendItem(item),
		QueuedAtMS: now,
	})
	if err := q.enqueue(entries...); err != nil {
		return false
	}
	a.startLocalWriteQueueReplay()
	return true
}

// enqueueLocalWriteOp durably queues one write for replay once the
// local host answers again. It reports false when queueing is
// impossible (no queue directory or a disk error).
func (a *App) enqueueLocalWriteOp(entry localWriteQueueEntry) bool {
	if a == nil {
		return false
	}
	q := a.localWriteQueue()
	if q == nil {
		return false
	}
	if entry.QueuedAtMS == 0 {
		entry.QueuedAtMS = time.Now().UnixMilli()
	}
	if err := q.enqueue(entry); err != nil {
		return false
	}
	a.startLocalWriteQueueReplay()
	return true
}

// flushLocalWriteQueueOnce makes one synchronous replay pass and
// reports whether the queue drained.
func (a *App) flushLocalWriteQueueOnce() bool {
	q := a.localWriteQueue()
	if q == nil {
		return true
	}
	return q.flush(a.localDocs)
}

// startLocalWriteQueueReplay launches the background replay loop the
// first time it is called for this App; later calls are no-ops while
// the loop runs. The loop re-arms after draining because a new outage
// write enqueues and calls this again.
func (a *App) startLocalWriteQueueReplay() {
	if a == nil || a.localWriteQueue() == nil {
		return
	}
	if _, loaded := localWriteQueueStarts.LoadOrStore(a, struct{}{}); loaded {
		return
	}
	go a.runLocalWriteQueueReplay()
}

func (a *App) runLocalWriteQueueReplay() {
	q := a.localWriteQueue()
	backoff := 500 * time.Millisecond
	for {
		if q.flush(a.localDocs) {
			// Close the enqueue race: under q.mu, either the append
			// already landed (isEmptyLocked sees it and the loop
			// continues) or it lands after the guard is deleted,
			// and its startLocalWriteQueueReplay spawns a fresh loop.
			q.mu.Lock()
			empty := q.isEmptyLocked()
			if empty {
				localWriteQueueStarts.Delete(a)
			}
			q.mu.Unlock()
			if empty {
				return
			}
			backoff = 500 * time.Millisecond
			continue
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > 5*time.Second {
			backoff = 5 * time.Second
		}
	}
}
