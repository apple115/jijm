package maingroup

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Config wires one workspace's main group.
type Config struct {
	// WorkspaceID names the local workspace the group belongs to. It is part of
	// every source pointer.
	WorkspaceID string
	// DeviceID names this replica. It is informational; delivery identity is
	// the Bot's stable id.
	DeviceID string
	Store    Store
	Delivery DeliveryPort
	Memory   MemoryPort
	// Dispatch runs delivery and memory work. A GUI replica leaves it off: the
	// workspace host owns execution and reads the same feed document.
	Dispatch bool
	// Async starts background work. nil means a goroutine.
	Async func(func())
	// Now and NewID are test seams.
	Now   func() time.Time
	NewID func() string
	// OnChange runs after any item mutation. It is called without the service
	// lock and may run on a background goroutine.
	OnChange func()
}

// Service is one workspace's main group.
type Service struct {
	workspaceID string
	deviceID    string
	store       Store
	delivery    DeliveryPort
	memory      MemoryPort
	dispatch    bool
	async       func(func())
	now         func() time.Time
	newID       func() string
	onChange    func()

	mu      sync.Mutex
	items   map[string]*Item
	order   []string
	queues  map[string]*botQueue
	queued  map[string]bool
	results map[string][]memoryOutcome
}

type botQueue struct {
	ops     []operation
	running bool
}

type operation struct {
	kind  string
	id    string
	scope string
	key   string
}

const (
	opRemember = "remember"
	opDeliver  = "deliver"
)

type memoryOutcome struct {
	messageID string
	entryID   string
	errText   string
}

// Open loads the durable feed and prepares the service. Loaded rows left in a
// transient state are recovered by the next Pump.
func Open(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("main group: store is required")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	async := cfg.Async
	if async == nil {
		async = func(fn func()) { go fn() }
	}
	newID := cfg.NewID
	if newID == nil {
		newID = randomID
	}
	s := &Service{
		workspaceID: strings.TrimSpace(cfg.WorkspaceID),
		deviceID:    strings.TrimSpace(cfg.DeviceID),
		store:       cfg.Store,
		delivery:    cfg.Delivery,
		memory:      cfg.Memory,
		dispatch:    cfg.Dispatch,
		async:       async,
		now:         now,
		newID:       newID,
		onChange:    cfg.OnChange,
		items:       make(map[string]*Item),
		queues:      make(map[string]*botQueue),
		queued:      make(map[string]bool),
		results:     make(map[string][]memoryOutcome),
	}
	items, err := cfg.Store.Load(nil)
	if err != nil {
		return nil, err
	}
	if err := s.install(items); err != nil {
		return nil, err
	}
	return s, nil
}

func randomID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

// install replaces the in-memory feed. Store order is by time then id.
func (s *Service) install(items []Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = make(map[string]*Item, len(items))
	s.order = s.order[:0]
	for _, item := range items {
		if strings.TrimSpace(item.ID) == "" {
			return fmt.Errorf("main group: item has no id")
		}
		if item.Kind == "" {
			item.Kind = ItemKindUser
		}
		if item.Kind == ItemKindUser && item.Target.Valid() {
			switch item.State {
			case "":
				item.State = StatePending
			case StateDelivering, StateWaitingMemory:
				// Delivery and memory waiting have no durable owner after a
				// restart; the row is offered to the queue again.
				item.State = StatePending
			}
		} else if item.State == "" {
			item.State = StateRecorded
		}
		if item.MemoryState == MemoryWriting {
			item.MemoryState = MemoryPending
		}
		stored := item.Clone()
		s.items[stored.ID] = &stored
		s.order = append(s.order, stored.ID)
	}
	sort.SliceStable(s.order, func(i, j int) bool {
		left, right := s.items[s.order[i]], s.items[s.order[j]]
		if !left.Time.Equal(right.Time) {
			return left.Time.Before(right.Time)
		}
		return left.ID < right.ID
	})
	return nil
}

// WorkspaceID reports the feed's workspace.
func (s *Service) WorkspaceID() string { return s.workspaceID }

// Items returns the feed in chronological order.
func (s *Service) Items() []Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Item, 0, len(s.order))
	for _, id := range s.order {
		if item := s.items[id]; item != nil {
			out = append(out, item.Clone())
		}
	}
	return out
}

// Item returns one row.
func (s *Service) Item(id string) (Item, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[strings.TrimSpace(id)]
	if item == nil {
		return Item{}, false
	}
	return item.Clone(), true
}

// Source returns the attribution pointer for one message. A memory write whose
// source cannot be produced is refused instead of silently losing it.
func (s *Service) Source(messageID string) (string, error) {
	item, ok := s.Item(messageID)
	if !ok || strings.TrimSpace(item.Text) == "" {
		return "", ErrSourceMissing
	}
	return s.sourceFor(item.ID), nil
}

func (s *Service) sourceFor(messageID string) string {
	workspace := s.workspaceID
	if workspace == "" {
		workspace = "local"
	}
	return "maingroup/" + workspace + "/" + messageID
}

// Submit records one message durably and, when it names a Bot, queues
// delivery. The returned row is immediately usable; transport runs in the
// background.
func (s *Service) Submit(text string, target *Target) (Item, error) {
	return s.SubmitID("", text, target)
}

// SubmitLocal records one message on a replica that does not execute: the
// workspace host picks it up from the same feed document.
func (s *Service) SubmitLocal(text string, target *Target) (Item, error) {
	return s.SubmitID("", text, target)
}

// SubmitID is Submit with a caller-supplied stable id. A repeated id returns
// the row already held, so a replay across a restart cannot duplicate a
// message or its delivery.
func (s *Service) SubmitID(id, text string, target *Target) (Item, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Item{}, ErrEmptyMessage
	}
	id = strings.TrimSpace(id)
	if id != "" {
		if item, ok := s.Item(id); ok {
			return item, nil
		}
		// Another replica may already have written this id.
		if err := s.Reload(nil); err != nil {
			return Item{}, err
		}
		if item, ok := s.Item(id); ok {
			return item, nil
		}
	}
	if id == "" {
		id = s.newID()
	}
	item := Item{
		ID:     id,
		Kind:   ItemKindUser,
		Text:   text,
		Author: "local",
		Time:   s.now(),
		State:  StateRecorded,
	}
	if target != nil && target.Valid() {
		item.Target = target.Clone()
		item.State = StatePending
	}
	if err := s.store.Append(nil, item); err != nil {
		return Item{}, err
	}
	s.mu.Lock()
	stored := item.Clone()
	s.items[stored.ID] = &stored
	s.order = append(s.order, stored.ID)
	s.mu.Unlock()
	s.changed()
	s.Pump()
	return item, nil
}

// Reload rereads the durable feed. Rows written by another replica become
// visible; in-flight work keeps its queue slot by id.
func (s *Service) Reload(ctx Context) error {
	items, err := s.store.Load(ctx)
	if err != nil {
		return err
	}
	return s.install(items)
}

// Pump queues every actionable row. It is safe to call repeatedly: an id
// already queued is not queued twice.
func (s *Service) Pump() {
	if !s.dispatch {
		return
	}
	started := make([]string, 0)
	s.mu.Lock()
	for _, id := range s.order {
		item := s.items[id]
		if item == nil || item.Kind != ItemKindUser || !item.Target.Valid() {
			continue
		}
		key := item.Target.Key()
		if item.MemoryState == MemoryPending || item.MemoryState == MemoryWriting {
			if s.enqueueLocked(key, opRemember, id, item.MemoryScope) {
				started = append(started, key)
			}
		}
		switch item.State {
		case StatePending, StateWaitingMemory, StateDelivering:
			if s.enqueueLocked(key, opDeliver, id, "") {
				started = append(started, key)
			}
		}
	}
	s.mu.Unlock()
	s.kick(started)
}

// enqueueLocked appends one operation in feed order and reports whether its
// bot queue must be started.
func (s *Service) enqueueLocked(botKey, kind, id, scope string) bool {
	opKey := kind + ":" + id
	if s.queued[opKey] {
		return false
	}
	q := s.queues[botKey]
	if q == nil {
		q = &botQueue{}
		s.queues[botKey] = q
	}
	s.queued[opKey] = true
	q.ops = append(q.ops, operation{kind: kind, id: id, scope: scope, key: opKey})
	if kind == opDeliver {
		// A task behind a pending remember is visibly waiting, not merely
		// pending; the barrier itself is the queue order.
		for _, queued := range q.ops {
			if queued.kind == opRemember {
				if item := s.items[id]; item != nil && item.State == StatePending {
					item.State = StateWaitingMemory
					itemCopy := item.Clone()
					s.store.Update(nil, itemCopy)
				}
				break
			}
		}
	}
	if q.running {
		return false
	}
	q.running = true
	return true
}

func (s *Service) kick(keys []string) {
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		key := key
		s.async(func() { s.drain(key) })
	}
}

// drain serves one Bot's queue in order. It never starts a second worker for
// the same Bot, so one execution order is kept without spawning an engine per
// message.
func (s *Service) drain(botKey string) {
	for {
		s.mu.Lock()
		q := s.queues[botKey]
		if q == nil || len(q.ops) == 0 {
			if q != nil {
				q.running = false
			}
			s.mu.Unlock()
			return
		}
		op := q.ops[0]
		q.ops = q.ops[1:]
		s.mu.Unlock()

		switch op.kind {
		case opRemember:
			s.runRemember(botKey, op)
		case opDeliver:
			s.runDeliver(botKey, op)
		}

		s.mu.Lock()
		delete(s.queued, op.key)
		s.mu.Unlock()
		s.changed()
	}
}

func (s *Service) runRemember(botKey string, op operation) {
	item, ok := s.Item(op.id)
	if !ok {
		return
	}
	scope := strings.TrimSpace(op.scope)
	if scope == "" {
		s.finishMemory(op.id, "", "记忆范围未指定")
		return
	}
	s.setMemory(item.ID, MemoryWriting, "", "", "")
	entryID := ""
	errText := ""
	if s.memory == nil {
		errText = "记忆服务不可用"
	} else {
		id, err := s.memory.Remember(nil, item, scope)
		if err != nil {
			errText = err.Error()
		} else {
			entryID = strings.TrimSpace(id)
			if entryID == "" {
				errText = "记忆写入没有返回条目"
			}
		}
	}
	if errText != "" {
		s.finishMemory(item.ID, "", errText)
		s.mu.Lock()
		s.results[botKey] = append(s.results[botKey], memoryOutcome{
			messageID: item.ID, errText: errText,
		})
		s.mu.Unlock()
		return
	}
	s.finishMemory(item.ID, entryID, "")
	s.mu.Lock()
	s.results[botKey] = append(s.results[botKey], memoryOutcome{
		messageID: item.ID, entryID: entryID,
	})
	s.mu.Unlock()
}

func (s *Service) finishMemory(messageID, entryID, errText string) {
	s.mu.Lock()
	if item := s.items[messageID]; item != nil {
		if errText != "" {
			item.MemoryState = MemoryFailed
			item.MemoryError = errText
			item.MemoryID = ""
		} else {
			item.MemoryState = MemoryCommitted
			item.MemoryError = ""
			item.MemoryID = entryID
		}
		stored := item.Clone()
		s.mu.Unlock()
		_ = s.store.Update(nil, stored)
		s.changed()
		return
	}
	s.mu.Unlock()
}

func (s *Service) runDeliver(botKey string, op operation) {
	item, ok := s.Item(op.id)
	if !ok {
		return
	}
	if !item.Target.Valid() {
		s.setState(item.ID, StateRecorded, "", item.Attempt)
		return
	}

	// Consume the memory outcomes produced before this task. A failed write is
	// an unmet prerequisite: the task is never delivered, and unrelated Bots
	// keep running because the outcomes are per Bot.
	s.mu.Lock()
	outcomes := s.results[botKey]
	s.results[botKey] = nil
	var failed []string
	var memoryIDs []string
	for _, outcome := range outcomes {
		if outcome.errText != "" {
			failed = append(failed, outcome.messageID)
			continue
		}
		memoryIDs = append(memoryIDs, outcome.entryID)
	}
	if len(failed) > 0 {
		blocked := s.items[op.id]
		if blocked == nil {
			s.mu.Unlock()
			return
		}
		blocked.State = StateError
		blocked.Error = "前置记忆写入失败，任务未投递：" + s.memoryFailureDetailLocked(failed)
		blocked.Requires = append([]string(nil), failed...)
		stored := blocked.Clone()
		s.mu.Unlock()
		_ = s.store.Update(nil, stored)
		s.changed()
		return
	}
	current := s.items[op.id]
	if current == nil {
		s.mu.Unlock()
		return
	}
	current.MemoryIDs = appendUnique(current.MemoryIDs, memoryIDs...)
	current.State = StateDelivering
	current.Error = ""
	stored := current.Clone()
	previous := current.ChatID
	s.mu.Unlock()
	_ = s.store.Update(nil, stored)
	s.changed()

	if s.delivery == nil {
		s.setState(op.id, StateError, "投递服务不可用", 0)
		return
	}
	var delivery Delivery
	var err error
	if previous != "" {
		delivery, err = s.delivery.Retry(nil, stored)
	} else {
		delivery, err = s.delivery.Deliver(nil, stored)
	}
	if err != nil {
		s.setState(op.id, StateError, err.Error(), 0)
		return
	}
	s.delivered(op.id, delivery)
}

func (s *Service) memoryFailureDetailLocked(ids []string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		if item := s.items[id]; item != nil && strings.TrimSpace(item.MemoryError) != "" {
			parts = append(parts, id+": "+item.MemoryError)
			continue
		}
		parts = append(parts, id)
	}
	return strings.Join(parts, "；")
}

func (s *Service) delivered(messageID string, delivery Delivery) {
	s.mu.Lock()
	item := s.items[messageID]
	if item == nil {
		s.mu.Unlock()
		return
	}
	item.ChatID = strings.TrimSpace(delivery.ChatID)
	item.ChatTitle = strings.TrimSpace(delivery.ChatTitle)
	item.RowID = strings.TrimSpace(delivery.RowID)
	// The executor may already have claimed the row; never move a running or
	// done item backwards.
	if rank(item.State) <= rank(StateDelivering) {
		item.State = StateQueued
	}
	stored := item.Clone()
	s.mu.Unlock()
	_ = s.store.Update(nil, stored)
	s.changed()
}

func (s *Service) setState(messageID, state, errText string, attempt int) {
	s.mu.Lock()
	item := s.items[messageID]
	if item == nil {
		s.mu.Unlock()
		return
	}
	item.State = state
	item.Error = errText
	if attempt > item.Attempt {
		item.Attempt = attempt
	}
	stored := item.Clone()
	s.mu.Unlock()
	_ = s.store.Update(nil, stored)
	s.changed()
}

func (s *Service) setMemory(messageID, state, entryID, errText, scope string) {
	s.mu.Lock()
	item := s.items[messageID]
	if item == nil {
		s.mu.Unlock()
		return
	}
	item.MemoryState = state
	if scope != "" {
		item.MemoryScope = scope
	}
	if entryID != "" {
		item.MemoryID = entryID
	}
	item.MemoryError = errText
	stored := item.Clone()
	s.mu.Unlock()
	_ = s.store.Update(nil, stored)
	s.changed()
}

// MarkState applies a delivery or execution state reported by the host. It is
// idempotent and never moves a done row backwards.
func (s *Service) MarkState(messageID, state, errText string, attempt int) {
	state = strings.TrimSpace(state)
	if state == "" {
		return
	}
	s.mu.Lock()
	item := s.items[strings.TrimSpace(messageID)]
	if item == nil {
		s.mu.Unlock()
		return
	}
	if item.State == StateDone && state != StateDone {
		s.mu.Unlock()
		return
	}
	if state == StateQueued && rank(item.State) > rank(StateQueued) {
		s.mu.Unlock()
		return
	}
	item.State = state
	item.Error = strings.TrimSpace(errText)
	if attempt > item.Attempt {
		item.Attempt = attempt
	}
	stored := item.Clone()
	s.mu.Unlock()
	_ = s.store.Update(nil, stored)
	s.changed()
}

// AttachReply projects one assistant row back into the feed. A stable reply id
// makes a replay idempotent.
func (s *Service) AttachReply(reply Item) (Item, error) {
	messageID := strings.TrimSpace(reply.ReplyTo)
	if messageID == "" {
		return Item{}, ErrMessageMissing
	}
	if _, ok := s.Item(messageID); !ok {
		return Item{}, ErrMessageMissing
	}
	if strings.TrimSpace(reply.ID) == "" {
		reply.ID = "reply-" + messageID
	}
	if existing, ok := s.Item(reply.ID); ok {
		return existing, nil
	}
	reply.Kind = ItemKindReply
	if reply.Time.IsZero() {
		reply.Time = s.now()
	}
	reply.State = StateDone
	if err := s.store.Append(nil, reply); err != nil {
		return Item{}, err
	}
	s.mu.Lock()
	stored := reply.Clone()
	s.items[stored.ID] = &stored
	s.order = append(s.order, stored.ID)
	if parent := s.items[messageID]; parent != nil {
		if parent.State != StateDone {
			parent.State = StateDone
			parent.Error = ""
			parentCopy := parent.Clone()
			defer func() { _ = s.store.Update(nil, parentCopy) }()
		}
	}
	s.mu.Unlock()
	s.changed()
	return reply, nil
}

// AddAssociation records a chat or row a delivered message produced. Repeated
// associations are ignored.
func (s *Service) AddAssociation(messageID string, assoc Association) error {
	assoc.ChatID = strings.TrimSpace(assoc.ChatID)
	if assoc.ChatID == "" {
		return nil
	}
	s.mu.Lock()
	item := s.items[strings.TrimSpace(messageID)]
	if item == nil {
		s.mu.Unlock()
		return ErrMessageMissing
	}
	for _, existing := range item.Associations {
		if existing.ChatID == assoc.ChatID && existing.RowID == assoc.RowID && existing.Kind == assoc.Kind {
			s.mu.Unlock()
			return nil
		}
	}
	item.Associations = append(item.Associations, assoc)
	stored := item.Clone()
	s.mu.Unlock()
	if err := s.store.Update(nil, stored); err != nil {
		return err
	}
	s.changed()
	return nil
}

// Remember attaches an explicit scoped remember request to one message. On a
// dispatching host the write runs before any later task to the same Bot.
func (s *Service) Remember(messageID, scope string) (Item, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return Item{}, fmt.Errorf("main group: memory scope is required")
	}
	s.mu.Lock()
	item := s.items[strings.TrimSpace(messageID)]
	if item == nil {
		s.mu.Unlock()
		return Item{}, ErrMessageMissing
	}
	if item.Kind != ItemKindUser || strings.TrimSpace(item.Text) == "" {
		s.mu.Unlock()
		return Item{}, ErrSourceMissing
	}
	if item.MemoryState == MemoryCommitted {
		copied := item.Clone()
		s.mu.Unlock()
		return copied, nil
	}
	item.MemoryScope = scope
	item.MemoryState = MemoryPending
	item.MemoryError = ""
	stored := item.Clone()
	s.mu.Unlock()
	if err := s.store.Update(nil, stored); err != nil {
		return Item{}, err
	}
	s.changed()
	s.Pump()
	return stored, nil
}

// Retry re-queues one failed message under its original id. A task blocked by
// a failed memory write retries those writes first.
func (s *Service) Retry(messageID string) (Item, error) {
	s.mu.Lock()
	item := s.items[strings.TrimSpace(messageID)]
	if item == nil {
		s.mu.Unlock()
		return Item{}, ErrMessageMissing
	}
	if item.Kind != ItemKindUser {
		s.mu.Unlock()
		return Item{}, ErrNotRetryable
	}
	retryMemory := item.MemoryState == MemoryFailed
	requires := append([]string(nil), item.Requires...)
	failedMemory := item.State == StateError && len(requires) > 0
	if !retryMemory && !failedMemory && item.State != StateError && item.State != StateInterrupted {
		s.mu.Unlock()
		return Item{}, ErrNotRetryable
	}
	for _, id := range requires {
		if memory := s.items[id]; memory != nil {
			memory.MemoryState = MemoryPending
			memory.MemoryError = ""
		}
	}
	if item.MemoryState == MemoryFailed {
		item.MemoryState = MemoryPending
		item.MemoryError = ""
	}
	delete(s.results, item.Target.Key())
	item.Requires = nil
	item.State = StatePending
	item.Error = ""
	item.Attempt++
	stored := item.Clone()
	s.mu.Unlock()
	if err := s.store.Update(nil, stored); err != nil {
		return Item{}, err
	}
	s.changed()
	s.Pump()
	return stored, nil
}

// changed notifies the app without the service lock.
func (s *Service) changed() {
	if s.onChange != nil {
		s.onChange()
	}
}

// rank orders the delivery state machine so a late report cannot move a row
// backwards.
func rank(state string) int {
	switch state {
	case StatePending:
		return 1
	case StateWaitingMemory:
		return 2
	case StateDelivering:
		return 3
	case StateQueued:
		return 4
	case StateRunning:
		return 5
	case StateDone:
		return 6
	case StateError, StateInterrupted:
		return 7
	case StateRecorded:
		return 8
	}
	return 0
}

func appendUnique(base []string, values ...string) []string {
	seen := make(map[string]bool, len(base)+len(values))
	out := make([]string, 0, len(base)+len(values))
	for _, value := range base {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
