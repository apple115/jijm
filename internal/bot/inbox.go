package bot

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
)

var runtimeSeq atomic.Uint64

type inboxState struct {
	Cursor   int            `json:"cursor"`
	Attempts map[string]int `json:"attempts,omitempty"`
}

type Batch struct {
	Groups   []EventGroup `json:"groups"`
	EventIDs []string     `json:"event_ids,omitempty"`
	start    int
	end      int
}

func (b *Batch) Len() int {
	n := 0
	for _, g := range b.Groups {
		n += len(g.Events)
	}
	return n
}

func (b *Batch) Events() []Event {
	out := make([]Event, 0, b.Len())
	for _, g := range b.Groups {
		out = append(out, g.Events...)
	}
	return out
}

type Inbox struct {
	mu          sync.Mutex
	store       store
	clock       Clock
	maxAttempts int
	events      []Event
	cursor      int
	attempts    map[string]int
	first       map[string]int
}

func OpenInbox(root string, clock Clock, maxAttempts int) (*Inbox, error) {
	if err := ensureRoot(root); err != nil {
		return nil, err
	}
	return openInbox(&fileStore{root: root}, clock, maxAttempts)
}

func openInbox(s store, clock Clock, maxAttempts int) (*Inbox, error) {
	if s == nil {
		return nil, errors.New("bot: missing store")
	}
	if clock == nil {
		clock = SystemClock()
	}
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	in := &Inbox{
		store:       s,
		clock:       clock,
		maxAttempts: maxAttempts,
		attempts:    make(map[string]int),
		first:       make(map[string]int),
	}
	events, state, err := s.loadInbox()
	if err != nil {
		return nil, err
	}
	for i := range events {
		if events[i].ID == "" {
			events[i].ID = eventID("evt", events[i].At, runtimeSeq.Add(1))
		}
		events[i].Payload = append(json.RawMessage(nil), events[i].Payload...)
		key := events[i].Key()
		if key != "" {
			if _, ok := in.first[key]; !ok {
				in.first[key] = i
			}
		}
	}
	in.events = events
	if state.Cursor < 0 {
		state.Cursor = 0
	}
	if state.Cursor > len(in.events) {
		state.Cursor = len(in.events)
	}
	in.cursor = state.Cursor
	if state.Attempts != nil {
		in.attempts = state.Attempts
	}

	for id := range in.attempts {
		if in.indexLocked(id) < in.cursor {
			delete(in.attempts, id)
		}
	}
	if err := in.saveStateLocked(); err != nil {
		return nil, err
	}
	return in, nil
}

func (in *Inbox) indexLocked(id string) int {
	for i := range in.events {
		if in.events[i].ID == id {
			return i
		}
	}
	return -1
}

func (in *Inbox) saveStateLocked() error {
	state := inboxState{Cursor: in.cursor, Attempts: in.attempts}
	return in.store.saveInboxState(state)
}

func (in *Inbox) Append(e Event) (Event, bool, error) {
	if e.Type == "" {
		return Event{}, false, errors.New("bot: event type is required")
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.appendLocked(e)
}

func (in *Inbox) appendLocked(e Event) (Event, bool, error) {
	now := in.clock.Now()
	if e.ID == "" {
		e.ID = eventID("evt", now, runtimeSeq.Add(1))
	}
	if e.At.IsZero() {
		e.At = now
	}
	e = e.Clone()
	key := e.Key()
	if key != "" {
		if idx, ok := in.first[key]; ok {
			return in.events[idx].Clone(), false, nil
		}
		e.DedupeKey = key
	}
	if err := in.store.appendEvent(e); err != nil {
		return Event{}, false, err
	}
	in.events = append(in.events, e)
	if key != "" {
		in.first[key] = len(in.events) - 1
	}
	return e.Clone(), true, nil
}

func (in *Inbox) Pending(limit int) []Event {
	in.mu.Lock()
	defer in.mu.Unlock()
	out := make([]Event, 0)
	for i := in.cursor; i < len(in.events); i++ {
		if limit > 0 && len(out) >= limit {
			break
		}
		if in.resolvedLocked(i) {
			continue
		}
		out = append(out, in.events[i].Clone())
	}
	return out
}

func (in *Inbox) resolvedLocked(i int) bool {
	e := in.events[i]
	if e.ID != "" && in.attempts[e.ID] >= in.maxAttempts {
		return true
	}
	key := e.Key()
	if key == "" {
		return false
	}
	idx, ok := in.first[key]
	return ok && idx != i
}

func (in *Inbox) Claim(limit int) (*Batch, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if limit <= 0 {
		limit = len(in.events) - in.cursor
	}
	start := in.cursor
	i := start
	pending := make([]Event, 0, limit)
	for i < len(in.events) && len(pending) < limit {
		if in.resolvedLocked(i) {
			if len(pending) == 0 {
				start = i + 1
			}
			i++
			continue
		}
		pending = append(pending, in.events[i].Clone())
		i++
	}
	if start != in.cursor {
		in.cursor = start
		if err := in.saveStateLocked(); err != nil {
			return nil, err
		}
	}
	if len(pending) == 0 {
		if in.cursor != i {
			in.cursor = i
			if err := in.saveStateLocked(); err != nil {
				return nil, err
			}
		}
		return &Batch{start: in.cursor, end: in.cursor}, nil
	}
	b := &Batch{start: start, end: i}
	for _, e := range pending {
		if n := len(b.Groups); n > 0 && e.ChatID != "" && b.Groups[n-1].ChatID == e.ChatID {
			b.Groups[n-1].Events = append(b.Groups[n-1].Events, e)
		} else {
			b.Groups = append(b.Groups, EventGroup{ChatID: e.ChatID, Events: []Event{e}})
		}
		b.EventIDs = append(b.EventIDs, e.ID)
	}
	return b, nil
}

func (in *Inbox) Complete(b *Batch) error {
	if b == nil {
		return nil
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if b.end > in.cursor {
		in.cursor = b.end
	}
	for _, id := range b.EventIDs {
		delete(in.attempts, id)
	}
	return in.saveStateLocked()
}

func (in *Inbox) Fail(b *Batch, reason string) ([]Event, error) {
	if b == nil {
		return nil, nil
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	now := in.clock.Now()
	var anomalies []Event
	for _, e := range b.Events() {
		if e.ID == "" {
			continue
		}
		in.attempts[e.ID]++
		if in.attempts[e.ID] < in.maxAttempts {
			continue
		}
		payload, err := json.Marshal(map[string]any{
			"failed_event_id":   e.ID,
			"failed_event_type": e.Type,
			"chat_id":           e.ChatID,
			"state":             e.State,
			"attempts":          in.attempts[e.ID],
			"reason":            reason,
		})
		if err != nil {
			return anomalies, err
		}
		anomaly := Event{
			Type:      TypeAnomaly,
			ChatID:    e.ChatID,
			Payload:   payload,
			At:        now,
			DedupeKey: "anomaly:" + e.ID,
			State:     "anomaly",
		}
		appended, ok, err := in.appendLocked(anomaly)
		if err != nil {
			return anomalies, err
		}
		if ok {
			anomalies = append(anomalies, appended)
		}
	}
	if err := in.saveStateLocked(); err != nil {
		return anomalies, err
	}
	return anomalies, nil
}

func (in *Inbox) Cursor() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.cursor
}

func (in *Inbox) Len() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.events)
}

func (in *Inbox) Attempts(id string) int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.attempts[id]
}
