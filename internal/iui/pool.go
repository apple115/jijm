package iui

import (
	"sync"
	"time"
)

const (
	DefaultMaxInstances   = 24
	DefaultStreamThrottle = 80 * time.Millisecond
)

// PoolConfig configures a single-writer background Pool of sandbox instances.
type PoolConfig struct {
	MaxInstances   int
	StreamThrottle time.Duration
	OnSnapshot     func(key BlockKey, snap Snapshot)
	OnActions      func(key BlockKey, actions []Action)
}

type poolEntry struct {
	key       BlockKey
	inst      *Instance
	used      uint64
	lastEval  time.Time
	hasSource bool
	src       string
	streaming bool
	hasPend   bool
	pendSrc   string
	pendStr   bool
	pendAt    time.Time
}

type dispatchItem struct {
	key       BlockKey
	handlerID string
	payload   any
}

// Pool manages LRU sandbox Instances on one dedicated background goroutine so
// no moejs.Runtime is ever accessed concurrently or on the UI thread.
type Pool struct {
	max       int
	throttle  time.Duration
	onSnap    func(BlockKey, Snapshot)
	onActions func(BlockKey, []Action)

	mu         sync.Mutex
	closed     bool
	entries    map[BlockKey]*poolEntry
	seen       uint64
	pendingSrc []BlockKey
	pendingSet map[BlockKey]bool
	dispatches []dispatchItem
	resets     []BlockKey
	toClose    []*Instance
	timer      *time.Timer

	wake chan struct{}
	done chan struct{}
}

// NewPool creates and starts a Pool. Call Close to stop its worker goroutine.
func NewPool(cfg PoolConfig) *Pool {
	maxInst := cfg.MaxInstances
	if maxInst <= 0 {
		maxInst = DefaultMaxInstances
	}
	throttle := cfg.StreamThrottle
	if throttle <= 0 {
		throttle = DefaultStreamThrottle
	}
	p := &Pool{
		max:        maxInst,
		throttle:   throttle,
		onSnap:     cfg.OnSnapshot,
		onActions:  cfg.OnActions,
		entries:    make(map[BlockKey]*poolEntry),
		pendingSet: make(map[BlockKey]bool),
		wake:       make(chan struct{}, 1),
		done:       make(chan struct{}),
	}
	go p.loop()
	return p
}

func (p *Pool) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Update queues a source update for key. Streaming updates are throttled per
// block (keeping only the latest source); closed updates flush immediately.
func (p *Pool) Update(key BlockKey, src string, streaming bool) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	e := p.getOrCreateLocked(key)
	e.used = p.nextUseLocked()
	if e.hasSource && e.src == src && e.streaming == streaming && !e.hasPend {
		p.mu.Unlock()
		return
	}
	e.hasPend = true
	e.pendSrc = src
	e.pendStr = streaming
	if streaming && !e.lastEval.IsZero() {
		next := e.lastEval.Add(p.throttle)
		if now := time.Now(); next.After(now) {
			e.pendAt = next
		} else {
			e.pendAt = time.Time{}
		}
	} else {
		e.pendAt = time.Time{}
	}
	if !p.pendingSet[key] {
		p.pendingSet[key] = true
		p.pendingSrc = append(p.pendingSrc, key)
	}
	p.mu.Unlock()
	p.signal()
}

// Dispatch queues an interaction callback. Consecutive events targeting the
// same (key, handlerID) coalesce to the latest payload so sliders stay smooth.
func (p *Pool) Dispatch(key BlockKey, handlerID string, payload any) {
	if handlerID == "" {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	// Coalesce if an earlier queued dispatch targets the same (key, handlerID)
	// and has not yet been drained.
	merged := false
	for i := len(p.dispatches) - 1; i >= 0; i-- {
		if p.dispatches[i].key == key && p.dispatches[i].handlerID == handlerID {
			p.dispatches[i].payload = payload
			merged = true
			break
		}
	}
	if !merged {
		p.dispatches = append(p.dispatches, dispatchItem{
			key:       key,
			handlerID: handlerID,
			payload:   payload,
		})
	}
	p.mu.Unlock()
	p.signal()
}

// Reset clears hook state for key and re-renders from initial values.
func (p *Pool) Reset(key BlockKey) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.resets = append(p.resets, key)
	p.mu.Unlock()
	p.signal()
}

// DropChat disposes all sandbox instances owned by chatID.
func (p *Pool) DropChat(chatID string) {
	p.mu.Lock()
	for k, e := range p.entries {
		if k.ChatID == chatID {
			if e.inst != nil {
				e.inst.rt.Interrupt("chat dropped")
				p.toClose = append(p.toClose, e.inst)
			}
			delete(p.entries, k)
			delete(p.pendingSet, k)
		}
	}
	p.pendingSrc = filterKeys(p.pendingSrc, func(k BlockKey) bool { return k.ChatID != chatID })
	p.dispatches = filterDispatches(p.dispatches, func(d dispatchItem) bool { return d.key.ChatID != chatID })
	p.resets = filterKeys(p.resets, func(k BlockKey) bool { return k.ChatID != chatID })
	p.mu.Unlock()
	p.signal()
}

// MigrateItem re-keys instances from oldItemID to newItemID within chatID so
// interactive state survives a streaming row turning into a committed row.
func (p *Pool) MigrateItem(chatID, oldItemID, newItemID string) {
	if chatID == "" || oldItemID == "" || newItemID == "" || oldItemID == newItemID {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var moves []BlockKey
	for k := range p.entries {
		if k.ChatID == chatID && k.ItemID == oldItemID {
			moves = append(moves, k)
		}
	}
	for _, oldKey := range moves {
		newKey := BlockKey{ChatID: chatID, ItemID: newItemID, Ordinal: oldKey.Ordinal}
		if _, exists := p.entries[newKey]; exists {
			continue
		}
		e := p.entries[oldKey]
		e.key = newKey
		delete(p.entries, oldKey)
		p.entries[newKey] = e
		if p.pendingSet[oldKey] {
			delete(p.pendingSet, oldKey)
			p.pendingSet[newKey] = true
		}
	}
	for i, k := range p.pendingSrc {
		if k.ChatID == chatID && k.ItemID == oldItemID {
			p.pendingSrc[i].ItemID = newItemID
		}
	}
	for i, d := range p.dispatches {
		if d.key.ChatID == chatID && d.key.ItemID == oldItemID {
			p.dispatches[i].key.ItemID = newItemID
		}
	}
	for i, k := range p.resets {
		if k.ChatID == chatID && k.ItemID == oldItemID {
			p.resets[i].ItemID = newItemID
		}
	}
}

// Close stops the background worker and frees every sandbox instance.
func (p *Pool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	p.mu.Unlock()
	p.signal()
	<-p.done
}

func (p *Pool) nextUseLocked() uint64 {
	p.seen++
	return p.seen
}

func (p *Pool) getOrCreateLocked(key BlockKey) *poolEntry {
	if e, ok := p.entries[key]; ok {
		return e
	}
	e := &poolEntry{key: key}
	p.entries[key] = e
	return e
}

func (p *Pool) loop() {
	defer close(p.done)
	defer p.cleanupAll()

	for {
		work := p.takeWork()
		if work.closed {
			return
		}
		didWork := false

		for _, inst := range work.toClose {
			inst.Close()
			didWork = true
		}
		for _, key := range work.resets {
			p.runReset(key)
			didWork = true
		}
		for _, item := range work.dispatches {
			p.runDispatch(item)
			didWork = true
		}
		for _, upd := range work.updates {
			p.runUpdate(upd.key, upd.src, upd.streaming)
			didWork = true
		}

		if didWork {
			continue
		}
		if !work.nextWake.IsZero() {
			p.scheduleWake(time.Until(work.nextWake))
		}
		<-p.wake
	}
}

type workUpdate struct {
	key       BlockKey
	src       string
	streaming bool
}

type workBatch struct {
	closed     bool
	toClose    []*Instance
	resets     []BlockKey
	dispatches []dispatchItem
	updates    []workUpdate
	nextWake   time.Time
}

func (p *Pool) takeWork() workBatch {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return workBatch{closed: true}
	}
	var batch workBatch
	if len(p.toClose) > 0 {
		batch.toClose = p.toClose
		p.toClose = nil
	}
	if len(p.resets) > 0 {
		batch.resets = p.resets
		p.resets = nil
	}
	if len(p.dispatches) > 0 {
		batch.dispatches = p.dispatches
		p.dispatches = nil
	}
	if len(p.pendingSrc) > 0 {
		now := time.Now()
		var keep []BlockKey
		for _, key := range p.pendingSrc {
			e := p.entries[key]
			if e == nil || !e.hasPend {
				delete(p.pendingSet, key)
				continue
			}
			if !e.pendAt.IsZero() && e.pendAt.After(now) {
				if batch.nextWake.IsZero() || e.pendAt.Before(batch.nextWake) {
					batch.nextWake = e.pendAt
				}
				keep = append(keep, key)
				continue
			}
			batch.updates = append(batch.updates, workUpdate{
				key:       key,
				src:       e.pendSrc,
				streaming: e.pendStr,
			})
			e.hasPend = false
			e.pendAt = time.Time{}
			delete(p.pendingSet, key)
		}
		p.pendingSrc = keep
	}
	return batch
}

func (p *Pool) scheduleWake(d time.Duration) {
	if d <= 0 {
		p.signal()
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	if p.timer != nil {
		p.timer.Stop()
	}
	p.timer = time.AfterFunc(d, p.signal)
}

func (p *Pool) ensureInstance(key BlockKey) (*Instance, *poolEntry, error) {
	p.mu.Lock()
	e := p.entries[key]
	if e == nil {
		p.mu.Unlock()
		return nil, nil, nil
	}
	e.used = p.nextUseLocked()
	if e.inst != nil {
		inst := e.inst
		p.mu.Unlock()
		return inst, e, nil
	}
	var evicted []*Instance
	for p.liveCountLocked() >= p.max {
		old := p.evictOneLocked(key)
		if old == nil {
			break
		}
		evicted = append(evicted, old)
	}
	p.mu.Unlock()
	for _, old := range evicted {
		old.Close()
	}

	inst, err := NewInstance()
	if err != nil {
		return nil, e, err
	}
	p.mu.Lock()
	cur := p.entries[key]
	if cur != e || p.closed {
		p.mu.Unlock()
		inst.Close()
		return nil, nil, nil
	}
	e.inst = inst
	p.mu.Unlock()
	return inst, e, nil
}

func (p *Pool) liveCountLocked() int {
	n := 0
	for _, e := range p.entries {
		if e.inst != nil {
			n++
		}
	}
	return n
}

func (p *Pool) evictOneLocked(keep BlockKey) *Instance {
	var oldest *poolEntry
	for k, e := range p.entries {
		if k == keep || e.inst == nil {
			continue
		}
		if oldest == nil || e.used < oldest.used {
			oldest = e
		}
	}
	if oldest == nil {
		return nil
	}
	inst := oldest.inst
	delete(p.entries, oldest.key)
	delete(p.pendingSet, oldest.key)
	return inst
}

func (p *Pool) runUpdate(key BlockKey, src string, streaming bool) {
	inst, e, err := p.ensureInstance(key)
	if err != nil {
		if p.onSnap != nil {
			p.onSnap(key, Snapshot{Streaming: streaming, Err: shortError(err.Error()), Rev: 1})
		}
		return
	}
	if inst == nil || e == nil {
		return
	}
	snap := inst.EvalSource(src, streaming)
	p.mu.Lock()
	if cur := p.entries[key]; cur == e {
		e.hasSource = true
		e.src = src
		e.streaming = streaming
		e.lastEval = time.Now()
	}
	closed := p.closed
	p.mu.Unlock()
	if !closed && p.onSnap != nil {
		p.onSnap(key, snap)
	}
}

func (p *Pool) runDispatch(item dispatchItem) {
	p.mu.Lock()
	e := p.entries[item.key]
	if e == nil || e.inst == nil {
		p.mu.Unlock()
		return
	}
	e.used = p.nextUseLocked()
	inst := e.inst
	p.mu.Unlock()

	snap, actions := inst.Dispatch(item.handlerID, item.payload)
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return
	}
	if p.onSnap != nil {
		p.onSnap(item.key, snap)
	}
	if len(actions) > 0 && p.onActions != nil {
		p.onActions(item.key, actions)
	}
}

func (p *Pool) runReset(key BlockKey) {
	p.mu.Lock()
	e := p.entries[key]
	if e == nil || e.inst == nil {
		p.mu.Unlock()
		return
	}
	e.used = p.nextUseLocked()
	inst := e.inst
	p.mu.Unlock()

	snap := inst.Reset()
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if !closed && p.onSnap != nil {
		p.onSnap(key, snap)
	}
}

func (p *Pool) cleanupAll() {
	p.mu.Lock()
	insts := p.toClose
	p.toClose = nil
	for k, e := range p.entries {
		if e.inst != nil {
			insts = append(insts, e.inst)
		}
		delete(p.entries, k)
	}
	p.mu.Unlock()
	for _, inst := range insts {
		inst.Close()
	}
}

func filterKeys(in []BlockKey, keep func(BlockKey) bool) []BlockKey {
	if len(in) == 0 {
		return nil
	}
	out := in[:0]
	for _, k := range in {
		if keep(k) {
			out = append(out, k)
		}
	}
	return out
}

func filterDispatches(in []dispatchItem, keep func(dispatchItem) bool) []dispatchItem {
	if len(in) == 0 {
		return nil
	}
	out := in[:0]
	for _, d := range in {
		if keep(d) {
			out = append(out, d)
		}
	}
	return out
}
