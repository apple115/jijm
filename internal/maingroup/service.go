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
	// ProjectID names the one project this feed belongs to. It is required:
	// two projects never share messages, drafts, memory barriers or results.
	ProjectID string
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
	// OnError reports a persistence or dispatch failure that could not be
	// attached to a row. It is called without the service lock.
	OnError func(error)
}

// Service is one workspace's main group.
type Service struct {
	workspaceID string
	projectID   string
	deviceID    string
	store       Store
	delivery    DeliveryPort
	memory      MemoryPort
	dispatch    bool
	async       func(func())
	now         func() time.Time
	newID       func() string
	onChange    func()
	onError     func(error)

	mu     sync.Mutex
	items  map[string]*Item
	order  []string
	queues map[string]*botQueue
	queued map[string]bool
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

// Open loads the durable feed and prepares the service. Loaded rows left in a
// transient state are recovered by the next Pump.
func Open(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("main group: store is required")
	}
	projectID := strings.TrimSpace(cfg.ProjectID)
	if projectID == "" {
		return nil, ErrProjectRequired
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
		projectID:   projectID,
		deviceID:    strings.TrimSpace(cfg.DeviceID),
		store:       cfg.Store,
		delivery:    cfg.Delivery,
		memory:      cfg.Memory,
		dispatch:    cfg.Dispatch,
		async:       async,
		now:         now,
		newID:       newID,
		onChange:    cfg.OnChange,
		onError:     cfg.OnError,
		items:       make(map[string]*Item),
		queues:      make(map[string]*botQueue),
		queued:      make(map[string]bool),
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

// install replaces the in-memory feed. Store order is by time then id. A live
// row that is further along than the snapshot is kept, so a reload racing the
// delivery queue never moves work backwards or drops a message appended after
// the snapshot was read.
func (s *Service) install(items []Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.installLocked(items)
}

func (s *Service) installLocked(items []Item) error {
	loaded := make(map[string]*Item, len(items)+len(s.items))
	order := make([]string, 0, len(items)+len(s.items))
	for _, item := range items {
		if strings.TrimSpace(item.ID) == "" {
			return fmt.Errorf("main group: item has no id")
		}
		normalized := normalizeLoadedItem(item)
		if normalized.Target.Valid() && normalized.Target.ProjectID != s.projectID {
			normalized.State = StateError
			normalized.Error = "目标属于另一个项目，未投递"
		}
		stored := normalized.Clone()
		loaded[stored.ID] = &stored
		order = append(order, stored.ID)
	}
	// Rows this replica appended after Load returned are newer than the
	// snapshot: keep them instead of discarding in-flight accepted work.
	for id, live := range s.items {
		if _, ok := loaded[id]; !ok {
			loaded[id] = live
			order = append(order, id)
		}
	}
	for id, live := range s.items {
		snapshot := loaded[id]
		if snapshot == nil {
			continue
		}
		merged := mergeItems(*snapshot, *live)
		loaded[id] = &merged
	}
	s.items = loaded
	s.order = order
	sort.SliceStable(s.order, func(i, j int) bool {
		left, right := s.items[s.order[i]], s.items[s.order[j]]
		if !left.Time.Equal(right.Time) {
			return left.Time.Before(right.Time)
		}
		return left.ID < right.ID
	})
	return nil
}

// normalizeLoadedItem repairs the transient states that have no owner after a
// restart: delivery is offered to the queue again, and a memory write left in
// "writing" is retried. A loaded row keeps its durable dependency list.
func normalizeLoadedItem(item Item) Item {
	if item.Kind == "" {
		item.Kind = ItemKindUser
	}
	if item.Kind == ItemKindUser && item.Target.Valid() {
		switch item.State {
		case "":
			item.State = StatePending
		case StateDelivering, StateWaitingMemory:
			item.State = StatePending
		}
	} else if item.State == "" {
		item.State = StateRecorded
	}
	if item.MemoryState == MemoryWriting {
		item.MemoryState = MemoryPending
	}
	return item
}

// mergeItems keeps the further-along state of a live row and unions the
// dependency references. The durable snapshot supplies fields the live copy
// has not reloaded yet; the live copy supplies state the snapshot predates.
func mergeItems(durable, live Item) Item {
	out := durable
	if rank(live.State) >= rank(durable.State) {
		out.State = live.State
		out.Error = live.Error
		if live.Attempt > out.Attempt {
			out.Attempt = live.Attempt
		}
	}
	if out.Attempt < live.Attempt {
		out.Attempt = live.Attempt
	}
	if memoryRank(live.MemoryState) >= memoryRank(durable.MemoryState) {
		out.MemoryScope = live.MemoryScope
		out.MemoryState = live.MemoryState
		out.MemoryID = live.MemoryID
		out.MemoryError = live.MemoryError
	}
	if out.Sender == "" {
		out.Sender = live.Sender
	}
	if out.ChatID == "" {
		out.ChatID = live.ChatID
	}
	if out.ChatTitle == "" {
		out.ChatTitle = live.ChatTitle
	}
	if out.RowID == "" {
		out.RowID = live.RowID
	}
	out.MemoryIDs = appendUnique(out.MemoryIDs, live.MemoryIDs...)
	out.Requires = appendUnique(out.Requires, live.Requires...)
	out.Associations = mergeAssociations(out.Associations, live.Associations)
	return out
}

func mergeAssociations(base, extra []Association) []Association {
	out := append([]Association(nil), base...)
	for _, candidate := range extra {
		found := false
		for _, existing := range out {
			if existing.ChatID == candidate.ChatID && existing.RowID == candidate.RowID && existing.Kind == candidate.Kind {
				found = true
				break
			}
		}
		if !found {
			out = append(out, candidate)
		}
	}
	return out
}

func memoryRank(state string) int {
	switch state {
	case MemoryPending:
		return 1
	case MemoryWriting:
		return 2
	case MemoryCommitted:
		return 3
	case MemoryFailed:
		return 3
	}
	return 0
}

// WorkspaceID reports the feed's workspace.
func (s *Service) WorkspaceID() string { return s.workspaceID }

// ProjectID reports the one project this feed belongs to.
func (s *Service) ProjectID() string { return s.projectID }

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
	return "maingroup/" + workspace + "/" + s.projectID + "/" + messageID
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
// message or its delivery. Reusing an id with a different sender, body or
// destination is refused instead of silently aiming the old row somewhere
// else.
func (s *Service) SubmitID(id, text string, target *Target) (Item, error) {
	return s.SubmitIDFrom("", id, text, target)
}

// SubmitIDFrom is SubmitID for a message that arrived over RPC. sender is the
// authenticated device id and is part of the idempotency identity.
func (s *Service) SubmitIDFrom(sender, id, text string, target *Target) (Item, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Item{}, ErrEmptyMessage
	}
	sender = strings.TrimSpace(sender)
	id = strings.TrimSpace(id)
	if target != nil && target.Valid() && strings.TrimSpace(target.ProjectID) != s.projectID {
		return Item{}, ErrForeignTarget
	}

	s.mu.Lock()
	if id != "" {
		if existing := s.items[id]; existing != nil {
			err := matchSubmission(*existing, sender, text, target)
			item := existing.Clone()
			s.mu.Unlock()
			return item, err
		}
		// Another replica may already have written this id. Load under the
		// same lock and merge, so a concurrent local update is never replaced
		// by the older snapshot.
		items, err := s.store.Load(nil)
		if err != nil {
			s.mu.Unlock()
			return Item{}, err
		}
		if err := s.installLocked(items); err != nil {
			s.mu.Unlock()
			return Item{}, err
		}
		if existing := s.items[id]; existing != nil {
			err := matchSubmission(*existing, sender, text, target)
			item := existing.Clone()
			s.mu.Unlock()
			return item, err
		}
	}
	if id == "" {
		for {
			id = s.newID()
			if _, exists := s.items[id]; !exists {
				break
			}
		}
	}
	item := Item{
		ID:     id,
		Kind:   ItemKindUser,
		Text:   text,
		Author: "local",
		Sender: sender,
		Time:   s.now(),
		State:  StateRecorded,
	}
	if target != nil && target.Valid() {
		item.Target = target.Clone()
		item.State = StatePending
	}
	if err := s.store.Append(nil, item); err != nil {
		s.mu.Unlock()
		return Item{}, err
	}
	stored := item.Clone()
	s.items[stored.ID] = &stored
	s.order = append(s.order, stored.ID)
	s.mu.Unlock()
	s.changed()
	s.Pump()
	return item, nil
}

func (s *Service) RememberNote(sender, id, text string, target Target, scope string) (Item, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Item{}, ErrEmptyMessage
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return Item{}, fmt.Errorf("main group: memory scope is required")
	}
	if !target.Valid() {
		return Item{}, ErrNoTarget
	}
	if strings.TrimSpace(target.ProjectID) != s.projectID {
		return Item{}, ErrForeignTarget
	}
	sender = strings.TrimSpace(sender)
	id = strings.TrimSpace(id)

	s.mu.Lock()
	if id != "" {
		if existing := s.items[id]; existing != nil {
			err := matchSubmissionScope(*existing, sender, text, &target, scope)
			item := existing.Clone()
			s.mu.Unlock()
			return item, err
		}
		items, err := s.store.Load(nil)
		if err != nil {
			s.mu.Unlock()
			return Item{}, err
		}
		if err := s.installLocked(items); err != nil {
			s.mu.Unlock()
			return Item{}, err
		}
		if existing := s.items[id]; existing != nil {
			err := matchSubmissionScope(*existing, sender, text, &target, scope)
			item := existing.Clone()
			s.mu.Unlock()
			return item, err
		}
	}
	if id == "" {
		for {
			id = s.newID()
			if _, exists := s.items[id]; !exists {
				break
			}
		}
	}
	item := Item{
		ID:          id,
		Kind:        ItemKindUser,
		Text:        text,
		Author:      "local",
		Sender:      sender,
		Time:        s.now(),
		State:       StateRecorded,
		Target:      target.Clone(),
		MemoryScope: scope,
		MemoryState: MemoryPending,
	}
	if err := s.store.Append(nil, item); err != nil {
		s.mu.Unlock()
		return Item{}, err
	}
	stored := item.Clone()
	s.items[stored.ID] = &stored
	s.order = append(s.order, stored.ID)
	s.mu.Unlock()
	s.changed()
	s.Pump()
	return item, nil
}

// matchSubmission decides whether a retry names the same request. The
// original row is never reinterpreted: a different body, destination or
// sender is a conflict.
func matchSubmission(item Item, sender, text string, target *Target) error {
	return matchSubmissionScope(item, sender, text, target, "")
}

func matchSubmissionScope(item Item, sender, text string, target *Target, scope string) error {
	if err := matchSubmissionBase(item, sender, text, target); err != nil {
		return err
	}
	if scope != "" && strings.TrimSpace(item.MemoryScope) != scope {
		return fmt.Errorf("%w: id %s has a different memory scope", ErrIDConflict, item.ID)
	}
	return nil
}

func matchSubmissionBase(item Item, sender, text string, target *Target) error {
	if item.Sender != sender {
		return fmt.Errorf("%w: id %s belongs to another sender", ErrIDConflict, item.ID)
	}
	if strings.TrimSpace(item.Text) != text {
		return fmt.Errorf("%w: id %s has a different body", ErrIDConflict, item.ID)
	}
	wantTarget := target != nil && target.Valid()
	if wantTarget != item.Target.Valid() {
		return fmt.Errorf("%w: id %s has a different destination", ErrIDConflict, item.ID)
	}
	if wantTarget && (item.Target.ProjectID != strings.TrimSpace(target.ProjectID) ||
		item.Target.BotID != strings.TrimSpace(target.BotID)) {
		return fmt.Errorf("%w: id %s has a different destination", ErrIDConflict, item.ID)
	}
	return nil
}

// Reload rereads the durable feed. Rows written by another replica become
// visible; in-flight work keeps its queue slot by id. Load and install run
// under one lock so a write that lands between them cannot be replaced by the
// older snapshot.
func (s *Service) Reload(ctx Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	items, err := s.store.Load(ctx)
	if err != nil {
		return err
	}
	return s.installLocked(items)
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
		if item.Target.ProjectID != s.projectID {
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
					if err := s.store.Update(nil, itemCopy); err != nil {
						s.reportError(err)
					}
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

func (s *Service) runRemember(_ string, op operation) {
	item, ok := s.Item(op.id)
	if !ok {
		return
	}
	scope := strings.TrimSpace(op.scope)
	if scope == "" {
		_ = s.finishMemory(op.id, "", "记忆范围未指定")
		return
	}
	if err := s.setMemory(item.ID, MemoryWriting, "", "", ""); err != nil {
		// The write state could not be made durable. Do not claim a memory
		// commit the feed cannot reproduce after a restart.
		return
	}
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
	_ = s.finishMemory(item.ID, entryID, errText)
	// A deliver queued behind this write may be waiting for the durable
	// outcome. Pump re-offers it now that the row has a terminal memory state.
	s.Pump()
}

func (s *Service) finishMemory(messageID, entryID, errText string) error {
	_, _, err := s.mutate(messageID, func(item *Item) {
		if errText != "" {
			item.MemoryState = MemoryFailed
			item.MemoryError = errText
			item.MemoryID = ""
			return
		}
		item.MemoryState = MemoryCommitted
		item.MemoryError = ""
		item.MemoryID = entryID
	})
	return err
}

func (s *Service) runDeliver(_ string, op operation) {
	item, ok := s.Item(op.id)
	if !ok {
		return
	}
	if !item.Target.Valid() {
		_ = s.setState(item.ID, StateRecorded, "", item.Attempt)
		return
	}
	if item.Target.ProjectID != s.projectID {
		_ = s.setState(item.ID, StateError, "目标属于另一个项目，未投递", item.Attempt)
		return
	}

	// The durable feed is the dependency record. Every earlier message to the
	// same Bot that carries a memory write is a prerequisite: a failed write
	// blocks this task, a pending one makes it wait, and a committed one
	// contributes its entry id to the prompt. Nothing here depends on a
	// transient in-memory outcome, so a restart preserves the barrier.
	s.mu.Lock()
	current := s.items[op.id]
	if current == nil {
		s.mu.Unlock()
		return
	}
	committed, failed, waiting := s.priorMemoryLocked(*current)
	if len(failed) > 0 {
		current.State = StateError
		current.Error = "前置记忆写入失败，任务未投递：" + s.memoryFailureDetailLocked(failed)
		current.Requires = append([]string(nil), failed...)
		stored := current.Clone()
		s.mu.Unlock()
		if err := s.store.Update(nil, stored); err != nil {
			s.reportError(err)
		}
		s.changed()
		return
	}
	if waiting {
		if current.State != StateWaitingMemory {
			current.State = StateWaitingMemory
			stored := current.Clone()
			s.mu.Unlock()
			if err := s.store.Update(nil, stored); err != nil {
				s.reportError(err)
			}
			s.changed()
			return
		}
		s.mu.Unlock()
		return
	}
	current.MemoryIDs = appendUnique(current.MemoryIDs, committed...)
	current.State = StateDelivering
	current.Error = ""
	stored := current.Clone()
	previous := current.ChatID
	s.mu.Unlock()
	if err := s.store.Update(nil, stored); err != nil {
		// Without a durable "delivering" record a crash would replay the row
		// as pending anyway; failing loudly is safer than an invisible retry.
		_ = s.setState(op.id, StateError, "投递状态保存失败："+err.Error(), stored.Attempt)
		return
	}
	s.changed()

	if s.delivery == nil {
		_ = s.setState(op.id, StateError, "投递服务不可用", 0)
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
		_ = s.setState(op.id, StateError, err.Error(), 0)
		return
	}
	if err := s.delivered(op.id, delivery); err != nil {
		_ = s.setState(op.id, StateError, "投递确认保存失败："+err.Error(), stored.Attempt)
	}
}

// priorMemoryLocked scans the feed before item for messages to the same Bot.
// Only that Bot's scope participates, so one project's failed write never
// blocks another project's queue.
func (s *Service) priorMemoryLocked(item Item) (committed, failed []string, waiting bool) {
	key := item.Target.Key()
	for _, id := range s.order {
		if id == item.ID {
			break
		}
		other := s.items[id]
		if other == nil || other.Kind != ItemKindUser || !other.Target.Valid() || other.Target.Key() != key {
			continue
		}
		switch other.MemoryState {
		case MemoryFailed:
			failed = append(failed, other.ID)
		case MemoryPending, MemoryWriting:
			waiting = true
		case MemoryCommitted:
			if other.MemoryID != "" {
				committed = append(committed, other.MemoryID)
			}
		default:
			if strings.TrimSpace(other.MemoryScope) != "" {
				waiting = true
			}
		}
	}
	return committed, failed, waiting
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

func (s *Service) delivered(messageID string, delivery Delivery) error {
	_, _, err := s.mutate(messageID, func(item *Item) {
		item.ChatID = strings.TrimSpace(delivery.ChatID)
		item.ChatTitle = strings.TrimSpace(delivery.ChatTitle)
		item.RowID = strings.TrimSpace(delivery.RowID)
		// The executor may already have claimed the row; never move a running
		// or done item backwards.
		if rank(item.State) <= rank(StateDelivering) {
			item.State = StateQueued
		}
	})
	return err
}

func (s *Service) setState(messageID, state, errText string, attempt int) error {
	_, _, err := s.mutate(messageID, func(item *Item) {
		item.State = state
		item.Error = errText
		if attempt > item.Attempt {
			item.Attempt = attempt
		}
	})
	return err
}

func (s *Service) setMemory(messageID, state, entryID, errText, scope string) error {
	_, _, err := s.mutate(messageID, func(item *Item) {
		item.MemoryState = state
		if scope != "" {
			item.MemoryScope = scope
		}
		if entryID != "" {
			item.MemoryID = entryID
		}
		item.MemoryError = errText
	})
	return err
}

// mutate applies one change to the live row and persists it under the same
// lock. Persisting inside the lock serializes writes with Reload, so a stale
// snapshot can never replace a newer row, and a failed write restores the
// in-memory value instead of pretending the change is durable.
func (s *Service) mutate(messageID string, fn func(*Item)) (Item, bool, error) {
	s.mu.Lock()
	item := s.items[strings.TrimSpace(messageID)]
	if item == nil {
		s.mu.Unlock()
		return Item{}, false, nil
	}
	before := item.Clone()
	fn(item)
	stored := item.Clone()
	if err := s.store.Update(nil, stored); err != nil {
		*item = before
		s.mu.Unlock()
		s.reportError(err)
		return Item{}, false, err
	}
	s.mu.Unlock()
	s.changed()
	return stored, true, nil
}

func (s *Service) reportError(err error) {
	if err != nil && s.onError != nil {
		s.onError(err)
	}
}

// MarkState applies a delivery or execution state reported by the host. It is
// idempotent and never moves a done row backwards. A persistence failure
// leaves the previous state in place and is reported to the caller's owner.
func (s *Service) MarkState(messageID, state, errText string, attempt int) error {
	state = strings.TrimSpace(state)
	if state == "" {
		return nil
	}
	s.mu.Lock()
	item := s.items[strings.TrimSpace(messageID)]
	if item == nil {
		s.mu.Unlock()
		return nil
	}
	if item.State == StateDone && state != StateDone {
		s.mu.Unlock()
		return nil
	}
	if state == StateQueued && rank(item.State) > rank(StateQueued) {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	_, _, err := s.mutate(messageID, func(item *Item) {
		item.State = state
		item.Error = strings.TrimSpace(errText)
		if attempt > item.Attempt {
			item.Attempt = attempt
		}
	})
	return err
}

// AttachReply projects one assistant row back into the feed. A stable reply id
// makes a replay idempotent, and a replay also repairs a parent left running
// by a crash between the reply append and the parent update.
func (s *Service) AttachReply(reply Item) (Item, error) {
	messageID := strings.TrimSpace(reply.ReplyTo)
	if messageID == "" {
		return Item{}, ErrMessageMissing
	}
	if strings.TrimSpace(reply.ID) == "" {
		reply.ID = "reply-" + messageID
	}
	reply.Kind = ItemKindReply
	if reply.Time.IsZero() {
		reply.Time = s.now()
	}
	reply.State = StateDone

	s.mu.Lock()
	parent := s.items[messageID]
	if parent == nil {
		s.mu.Unlock()
		return Item{}, ErrMessageMissing
	}
	existing := s.items[reply.ID]
	if existing != nil {
		copied := existing.Clone()
		s.mu.Unlock()
		if _, _, err := s.mutate(messageID, func(item *Item) {
			if item.State != StateDone {
				item.State = StateDone
				item.Error = ""
			}
		}); err != nil {
			return Item{}, err
		}
		return copied, nil
	}
	if err := s.store.Append(nil, reply); err != nil {
		s.mu.Unlock()
		return Item{}, err
	}
	stored := reply.Clone()
	s.items[stored.ID] = &stored
	s.order = append(s.order, stored.ID)
	s.mu.Unlock()
	if _, _, err := s.mutate(messageID, func(item *Item) {
		if item.State != StateDone {
			item.State = StateDone
			item.Error = ""
		}
	}); err != nil {
		return Item{}, err
	}
	s.changed()
	return stored, nil
}

// Import moves one row from the pre-project workspace feed into this project
// feed. It is deliberately conservative: an addressed row must name this
// project, and an unaddressed row is imported only when its parent reply is
// already here. Anything else stays in the legacy record instead of being
// guessed into a project.
func (s *Service) Import(item Item) (bool, error) {
	item.ID = strings.TrimSpace(item.ID)
	if item.ID == "" {
		return false, fmt.Errorf("main group: imported item has no id")
	}
	if item.Target.Valid() && strings.TrimSpace(item.Target.ProjectID) != s.projectID {
		return false, ErrForeignTarget
	}
	if !item.Target.Valid() && strings.TrimSpace(item.ReplyTo) == "" {
		return false, nil
	}
	s.mu.Lock()
	if s.items[item.ID] != nil {
		s.mu.Unlock()
		return false, nil
	}
	if !item.Target.Valid() {
		parent := s.items[strings.TrimSpace(item.ReplyTo)]
		if parent == nil || !parent.Target.Valid() || parent.Target.ProjectID != s.projectID {
			s.mu.Unlock()
			return false, nil
		}
	}
	normalized := normalizeLoadedItem(item)
	if normalized.Kind == "" {
		normalized.Kind = ItemKindUser
	}
	if err := s.store.Append(nil, normalized); err != nil {
		s.mu.Unlock()
		return false, err
	}
	stored := normalized.Clone()
	s.items[stored.ID] = &stored
	s.order = append(s.order, stored.ID)
	sort.SliceStable(s.order, func(i, j int) bool {
		left, right := s.items[s.order[i]], s.items[s.order[j]]
		if !left.Time.Equal(right.Time) {
			return left.Time.Before(right.Time)
		}
		return left.ID < right.ID
	})
	s.mu.Unlock()
	s.changed()
	return true, nil
}

// AddAssociation records a chat or row a delivered message produced. Repeated
// associations are ignored.
func (s *Service) AddAssociation(messageID string, assoc Association) error {
	assoc.ChatID = strings.TrimSpace(assoc.ChatID)
	if assoc.ChatID == "" {
		return nil
	}
	_, found, err := s.mutate(messageID, func(item *Item) {
		for _, existing := range item.Associations {
			if existing.ChatID == assoc.ChatID && existing.RowID == assoc.RowID && existing.Kind == assoc.Kind {
				return
			}
		}
		item.Associations = append(item.Associations, assoc)
	})
	if err != nil {
		return err
	}
	if !found {
		return ErrMessageMissing
	}
	return nil
}

// Remember attaches an explicit scoped remember request to one message. On a
// dispatching host the write runs before any later task to the same Bot.
func (s *Service) Remember(messageID, scope string) (Item, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return Item{}, fmt.Errorf("main group: memory scope is required")
	}
	messageID = strings.TrimSpace(messageID)
	item, ok := s.Item(messageID)
	if !ok {
		return Item{}, ErrMessageMissing
	}
	if item.Kind != ItemKindUser || strings.TrimSpace(item.Text) == "" {
		return Item{}, ErrSourceMissing
	}
	if item.MemoryState == MemoryCommitted {
		return item, nil
	}
	stored, found, err := s.mutate(messageID, func(item *Item) {
		item.MemoryScope = scope
		item.MemoryState = MemoryPending
		item.MemoryError = ""
	})
	if err != nil {
		return Item{}, err
	}
	if !found {
		return Item{}, ErrMessageMissing
	}
	s.Pump()
	return stored, nil
}

// Retry re-queues one failed message under its original id. A task blocked by
// a failed memory write retries those writes first; the retry is refused when
// a named prerequisite no longer exists, because the barrier cannot be
// satisfied from memory alone.
func (s *Service) Retry(messageID string) (Item, error) {
	messageID = strings.TrimSpace(messageID)
	s.mu.Lock()
	item := s.items[messageID]
	if item == nil {
		s.mu.Unlock()
		return Item{}, ErrMessageMissing
	}
	if item.Kind != ItemKindUser {
		s.mu.Unlock()
		return Item{}, ErrNotRetryable
	}
	retryMemory := item.MemoryState == MemoryFailed
	rememberOnly := item.MemoryScope != "" && item.ChatID == "" && item.State == StateRecorded
	requires := append([]string(nil), item.Requires...)
	failedMemory := item.State == StateError && len(requires) > 0
	if !retryMemory && !failedMemory && item.State != StateError && item.State != StateInterrupted {
		s.mu.Unlock()
		return Item{}, ErrNotRetryable
	}
	// Collect every failed prerequisite, named or discovered from the durable
	// feed, so one Retry either restores the whole barrier or changes nothing.
	failed := append([]string(nil), requires...)
	if item.Target.Valid() {
		_, priorFailed, _ := s.priorMemoryLocked(*item)
		failed = appendUnique(failed, priorFailed...)
	}
	for _, id := range failed {
		memory := s.items[id]
		if memory == nil {
			s.mu.Unlock()
			return Item{}, fmt.Errorf("%w: prerequisite %s", ErrSourceMissing, id)
		}
	}
	for _, id := range failed {
		memory := s.items[id]
		if memory.MemoryState == MemoryFailed {
			memory.MemoryState = MemoryPending
			memory.MemoryError = ""
			if err := s.store.Update(nil, memory.Clone()); err != nil {
				s.mu.Unlock()
				s.reportError(err)
				return Item{}, err
			}
		}
	}
	if item.MemoryState == MemoryFailed {
		item.MemoryState = MemoryPending
		item.MemoryError = ""
	}
	item.Requires = nil
	if !rememberOnly {
		item.State = StatePending
	}
	item.Error = ""
	item.Attempt++
	stored := item.Clone()
	if err := s.store.Update(nil, stored); err != nil {
		s.mu.Unlock()
		s.reportError(err)
		return Item{}, err
	}
	s.mu.Unlock()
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
