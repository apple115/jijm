package localstore

import (
	"context"
	"sync"
	"time"

	"jijm/internal/doc"
)

const defaultBatchWindow = 25 * time.Millisecond

type opKind uint8

const (
	opAppendWorkspace opKind = iota + 1
	opAppendChat
	opCompactWorkspace
	opCompactChat
	opDeleteChat
	opTask
)

type queuedItem struct {
	kind    opKind
	chatID  string
	ops     []doc.Op
	wsSnap  *doc.Workspace
	chSnap  *doc.ChatDoc
	pending []doc.Op
	task    func() error
}

type OpWriter struct {
	store       *doc.Store
	batchWindow time.Duration

	mu           sync.Mutex
	queue        []queuedItem
	inFlight     map[string]int
	totalPending int
	urgent       bool
	closed       bool
	flushWaiters []chan error
	lastErr      error
	onErr        func(error)
	onFlushed    func(touchedChats []string, deletedChats []string)

	wake chan struct{}
	done chan struct{}
}

func NewOpWriter(store *doc.Store, batchWindow time.Duration) *OpWriter {
	if batchWindow <= 0 {
		batchWindow = defaultBatchWindow
	}
	w := &OpWriter{
		store:       store,
		batchWindow: batchWindow,
		inFlight:    make(map[string]int),
		wake:        make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
	go w.loop()
	return w
}

func (w *OpWriter) SetErrorHandler(fn func(error)) {
	w.mu.Lock()
	w.onErr = fn
	w.mu.Unlock()
}

func (w *OpWriter) SetFlushedHandler(fn func(touchedChats []string, deletedChats []string)) {
	w.mu.Lock()
	w.onFlushed = fn
	w.mu.Unlock()
}

func (w *OpWriter) HasPendingChat(chatID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inFlight[chatID] > 0
}

func (w *OpWriter) HasAnyPending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.totalPending > 0
}

func (w *OpWriter) AppendWorkspaceOp(op doc.Op, urgent bool) {
	w.AppendWorkspaceOps([]doc.Op{op}, urgent)
}

func (w *OpWriter) AppendWorkspaceOps(ops []doc.Op, urgent bool) {
	if len(ops) == 0 {
		return
	}
	copied := append([]doc.Op(nil), ops...)
	w.enqueue(queuedItem{kind: opAppendWorkspace, ops: copied}, "", urgent)
}

func (w *OpWriter) AppendChatOp(chatID string, op doc.Op, urgent bool) {
	w.AppendChatOps(chatID, []doc.Op{op}, urgent)
}

func (w *OpWriter) AppendChatOps(chatID string, ops []doc.Op, urgent bool) {
	if chatID == "" || len(ops) == 0 {
		return
	}
	copied := append([]doc.Op(nil), ops...)
	w.enqueue(queuedItem{kind: opAppendChat, chatID: chatID, ops: copied}, chatID, urgent)
}

func (w *OpWriter) CompactWorkspace(snap *doc.Workspace, pending []doc.Op) {
	if snap == nil {
		return
	}
	w.enqueue(queuedItem{
		kind:    opCompactWorkspace,
		wsSnap:  snap,
		pending: append([]doc.Op(nil), pending...),
	}, "", false)
}

func (w *OpWriter) CompactChat(chatID string, snap *doc.ChatDoc, pending []doc.Op) {
	if chatID == "" || snap == nil {
		return
	}
	w.enqueue(queuedItem{
		kind:    opCompactChat,
		chatID:  chatID,
		chSnap:  snap,
		pending: append([]doc.Op(nil), pending...),
	}, chatID, false)
}

func (w *OpWriter) DeleteChat(chatID string) {
	if chatID == "" {
		return
	}
	w.enqueue(queuedItem{kind: opDeleteChat, chatID: chatID}, chatID, true)
}

func (w *OpWriter) EnqueueTask(urgent bool, fn func() error) {
	if fn == nil {
		return
	}
	w.enqueue(queuedItem{kind: opTask, task: fn}, "", urgent)
}

func itemWeight(item queuedItem) int {
	if (item.kind == opAppendWorkspace || item.kind == opAppendChat) && len(item.ops) > 0 {
		return len(item.ops)
	}
	return 1
}

func (w *OpWriter) enqueue(item queuedItem, chatKey string, urgent bool) {
	weight := itemWeight(item)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if n := len(w.queue); n > 0 {
		last := &w.queue[n-1]
		if item.kind == opAppendWorkspace && last.kind == opAppendWorkspace {
			last.ops = append(last.ops, item.ops...)
			w.totalPending += weight
			if urgent {
				w.urgent = true
			}
			w.mu.Unlock()
			w.signal()
			return
		}
		if item.kind == opAppendChat && last.kind == opAppendChat && last.chatID == item.chatID {
			last.ops = append(last.ops, item.ops...)
			w.inFlight[chatKey] += weight
			w.totalPending += weight
			if urgent {
				w.urgent = true
			}
			w.mu.Unlock()
			w.signal()
			return
		}
	}
	w.queue = append(w.queue, item)
	if chatKey != "" {
		w.inFlight[chatKey] += weight
	}
	w.totalPending += weight
	if urgent {
		w.urgent = true
	}
	w.mu.Unlock()
	w.signal()
}

func (w *OpWriter) Flush(ctx context.Context) error {
	ch := make(chan error, 1)
	w.mu.Lock()
	if w.closed {
		err := w.lastErr
		w.mu.Unlock()
		return err
	}
	if len(w.queue) == 0 && w.totalPending == 0 {
		err := w.lastErr
		w.lastErr = nil
		w.mu.Unlock()
		return err
	}
	w.urgent = true
	w.flushWaiters = append(w.flushWaiters, ch)
	w.mu.Unlock()
	w.signal()

	if ctx == nil {
		return <-ch
	}
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *OpWriter) Close(ctx context.Context) error {
	flushErr := w.Flush(ctx)
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		w.urgent = true
	}
	w.mu.Unlock()
	w.signal()
	if ctx == nil {
		<-w.done
		return flushErr
	}
	select {
	case <-w.done:
		return flushErr
	case <-ctx.Done():
		if flushErr != nil {
			return flushErr
		}
		return ctx.Err()
	}
}

func (w *OpWriter) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *OpWriter) loop() {
	defer close(w.done)
	var timer *time.Timer
	var timerC <-chan time.Time
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerC = nil
		}
	}
	defer stopTimer()

	for {
		w.mu.Lock()
		hasWork := len(w.queue) > 0
		isUrgent := w.urgent || len(w.flushWaiters) > 0 || w.closed
		isClosed := w.closed
		w.mu.Unlock()

		if hasWork && isUrgent {
			stopTimer()
			w.drainBatch()
			continue
		}
		if !hasWork {
			stopTimer()
			w.resolveWaiters(nil)
			if isClosed {
				return
			}
			<-w.wake
			continue
		}
		if timer == nil {
			timer = time.NewTimer(w.batchWindow)
			timerC = timer.C
		}
		select {
		case <-w.wake:
		case <-timerC:
			stopTimer()
			w.drainBatch()
		}
	}
}

func (w *OpWriter) drainBatch() {
	w.mu.Lock()
	batch := w.queue
	w.queue = nil
	w.urgent = false
	w.mu.Unlock()
	if len(batch) == 0 {
		return
	}

	var firstErr error
	var touchedChats []string
	var deletedChats []string
	touchedSet := make(map[string]bool)
	deletedSet := make(map[string]bool)

	for _, item := range batch {
		err := w.execItem(item)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			w.reportError(err)
		} else if item.chatID != "" {
			if item.kind == opDeleteChat {
				if !deletedSet[item.chatID] {
					deletedSet[item.chatID] = true
					deletedChats = append(deletedChats, item.chatID)
				}
			} else if !touchedSet[item.chatID] {
				touchedSet[item.chatID] = true
				touchedChats = append(touchedChats, item.chatID)
			}
		}
		w.markDone(item)
	}

	w.mu.Lock()
	if firstErr != nil {
		w.lastErr = firstErr
	}
	remaining := len(w.queue)
	flushedHook := w.onFlushed
	w.mu.Unlock()

	if flushedHook != nil && (len(touchedChats) > 0 || len(deletedChats) > 0) {
		flushedHook(touchedChats, deletedChats)
	}
	if remaining == 0 {
		w.resolveWaiters(firstErr)
	}
}

func (w *OpWriter) execItem(item queuedItem) error {
	switch item.kind {
	case opAppendWorkspace:
		return w.store.AppendWorkspaceOps(item.ops)
	case opAppendChat:
		return w.store.AppendChatOps(item.chatID, item.ops)
	case opCompactWorkspace:
		return w.store.CompactWorkspaceWithPending(item.wsSnap, item.pending)
	case opCompactChat:
		return w.store.CompactChatWithPending(item.chSnap, item.pending)
	case opDeleteChat:
		return w.store.DeleteChat(item.chatID)
	case opTask:
		if item.task != nil {
			return item.task()
		}
		return nil
	default:
		return nil
	}
}

func (w *OpWriter) markDone(item queuedItem) {
	count := itemWeight(item)
	w.mu.Lock()
	if item.chatID != "" {
		w.inFlight[item.chatID] -= count
		if w.inFlight[item.chatID] <= 0 {
			delete(w.inFlight, item.chatID)
		}
	}
	w.totalPending -= count
	if w.totalPending < 0 {
		w.totalPending = 0
	}
	w.mu.Unlock()
}

func (w *OpWriter) resolveWaiters(err error) {
	w.mu.Lock()
	if len(w.queue) > 0 || w.totalPending > 0 {
		w.mu.Unlock()
		return
	}
	waiters := w.flushWaiters
	w.flushWaiters = nil
	if err == nil {
		err = w.lastErr
	}
	w.lastErr = nil
	w.mu.Unlock()
	for _, ch := range waiters {
		ch <- err
		close(ch)
	}
}

func (w *OpWriter) reportError(err error) {
	w.mu.Lock()
	fn := w.onErr
	w.mu.Unlock()
	if fn != nil {
		fn(err)
	}
}
