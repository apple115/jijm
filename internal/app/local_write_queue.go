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

const localWriteQueueFile = "local-write-queue.jsonl"

const (
	localWriteOpCreateChatRow  = "create_chat_row"
	localWriteOpAppendChatItem = "append_chat_item"
	localWriteOpRemoveChat     = "remove_chat"
)

type localWriteQueueEntry struct {
	Op         string        `json:"op"`
	ChatID     string        `json:"chat_id"`
	Chat       core.Chat     `json:"chat,omitempty"`
	Item       core.ChatItem `json:"item,omitempty"`
	QueuedAtMS int64         `json:"queued_at_ms"`
}

type localWriteQueue struct {
	dir string
	mu  sync.Mutex

	inbox      chan localWriteBatch
	writerOnce sync.Once
}

type localWriteBatch struct {
	lines [][]byte
	ack   chan error
}

func (q *localWriteQueue) path() string { return filepath.Join(q.dir, localWriteQueueFile) }

var (
	localWriteQueues      sync.Map
	localWriteQueueStarts sync.Map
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

func (q *localWriteQueue) flush(store localDocsAPI) error {
	entries, tail, err := q.snapshot()
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		if len(tail) > 0 {
			return errors.New("local write queue: unparseable entry")
		}
		return nil
	}
	if store == nil {
		return errors.New("local write queue: document store unavailable")
	}
	for _, line := range entries {
		if err := applyLocalWriteEntry(store, line.entry); err != nil {
			return err
		}
		q.dequeueRaw(line.raw)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.isEmptyLocked() {
		return nil
	}
	return errors.New("local write queue: entries remain")
}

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

		Item:       localHostDocAppendItem(item),
		QueuedAtMS: now,
	})
	if err := q.enqueue(entries...); err != nil {
		return false
	}
	a.startLocalWriteQueueReplay()
	return true
}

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

func (a *App) flushLocalWriteQueueOnce() bool {
	q := a.localWriteQueue()
	if q == nil {
		return true
	}
	return q.flush(a.localDocs) == nil
}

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
	var lastErr string
	for {
		if err := q.flush(a.localDocs); err == nil {
			lastErr = ""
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
		} else if msg := err.Error(); msg != lastErr {
			lastErr = msg
			a.submit(func() {
				if !a.stopping {
					a.notify("本地文档写入失败，正在重试："+msg, true)
				}
			})
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > 5*time.Second {
			backoff = 5 * time.Second
		}
	}
}
