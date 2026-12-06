package bot

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"jijm/internal/cron"
)

const timerEventType = "timer.follow_up"

type timersFile struct {
	Version int     `json:"version"`
	Timers  []Timer `json:"timers"`
}

type timerEventPayload struct {
	TimerID string          `json:"timer_id"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Timers persists one-shot and recurring wake-ups for a single bot.
type Timers struct {
	mu       sync.Mutex
	store    store
	clock    Clock
	openedAt time.Time
	timers   []Timer
}

// OpenTimers loads the file-backed timer set under root.
func OpenTimers(root string, clock Clock) (*Timers, error) {
	if err := ensureRoot(root); err != nil {
		return nil, err
	}
	return openTimers(&fileStore{root: root}, clock)
}

func openTimers(s store, clock Clock) (*Timers, error) {
	if s == nil {
		return nil, errors.New("bot: missing store")
	}
	if clock == nil {
		clock = SystemClock()
	}
	t := &Timers{store: s, clock: clock, openedAt: clock.Now()}
	timers, err := s.loadTimers()
	if err != nil {
		return nil, err
	}
	for _, timer := range timers {
		t.timers = append(t.timers, timer.clone())
	}
	t.sortLocked()
	return t, nil
}

func (t *Timers) sortLocked() {
	sort.SliceStable(t.timers, func(i, j int) bool {
		if t.timers[i].FireAt.Equal(t.timers[j].FireAt) {
			return t.timers[i].ID < t.timers[j].ID
		}
		return t.timers[i].FireAt.Before(t.timers[j].FireAt)
	})
}

func (t *Timers) saveLocked() error {
	if t.timers == nil {
		t.timers = []Timer{}
	}
	return t.store.saveTimers(t.timers)
}

// Add stores a timer. Missing IDs, EventType and CreatedAt are filled in.
func (t *Timers) Add(timer Timer) (Timer, error) {
	if timer.FireAt.IsZero() {
		return Timer{}, errors.New("bot: timer fire time is required")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock.Now()
	if timer.ID == "" {
		timer.ID = eventID("timer", now, runtimeSeq.Add(1))
	}
	if timer.EventType == "" {
		timer.EventType = timerEventType
	}
	if timer.CreatedAt.IsZero() {
		timer.CreatedAt = now
	}
	timer = timer.clone()
	for _, existing := range t.timers {
		if existing.ID == timer.ID {
			return Timer{}, errors.New("bot: duplicate timer id")
		}
	}
	next := append(append([]Timer(nil), t.timers...), timer)
	old := t.timers
	t.timers = next
	t.sortLocked()
	if err := t.saveLocked(); err != nil {
		t.timers = old
		return Timer{}, err
	}
	return timer.clone(), nil
}

// AddFollowUp schedules one "come back and look" timer for a chat.
func (t *Timers) AddFollowUp(chatID string, at time.Time, payload json.RawMessage) (Timer, error) {
	return t.Add(Timer{ChatID: chatID, FireAt: at, Payload: payload})
}

func (t *Timers) Upsert(timer Timer) (Timer, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.upsertLocked(timer)
}

func (t *Timers) upsertLocked(timer Timer) (Timer, error) {
	if timer.FireAt.IsZero() {
		return Timer{}, errors.New("bot: timer fire time is required")
	}
	now := t.clock.Now()
	if timer.ID == "" {
		timer.ID = eventID("timer", now, runtimeSeq.Add(1))
	}
	if timer.EventType == "" {
		timer.EventType = timerEventType
	}
	if timer.CreatedAt.IsZero() {
		timer.CreatedAt = now
	}
	timer = timer.clone()
	next := make([]Timer, 0, len(t.timers)+1)
	replaced := false
	for _, existing := range t.timers {
		if existing.ID == timer.ID {
			next = append(next, timer)
			replaced = true
			continue
		}
		next = append(next, existing)
	}
	if !replaced {
		next = append(next, timer)
	}
	old := t.timers
	t.timers = next
	t.sortLocked()
	if err := t.saveLocked(); err != nil {
		t.timers = old
		return Timer{}, err
	}
	return timer.clone(), nil
}

// Cancel removes a timer. It reports whether the timer existed.
func (t *Timers) Cancel(id string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Timer, 0, len(t.timers))
	found := false
	for _, timer := range t.timers {
		if timer.ID == id {
			found = true
			continue
		}
		out = append(out, timer)
	}
	if !found {
		return false, nil
	}
	old := t.timers
	t.timers = out
	if err := t.saveLocked(); err != nil {
		t.timers = old
		return false, err
	}
	return true, nil
}

// All returns the persisted timers sorted by fire time.
func (t *Timers) All() []Timer {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Timer, 0, len(t.timers))
	for _, timer := range t.timers {
		out = append(out, timer.clone())
	}
	return out
}

// Due returns timers due at or before now, in fire order.
func (t *Timers) Due(now time.Time) []Timer {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []Timer
	for _, timer := range t.timers {
		if !timer.FireAt.After(now) {
			out = append(out, timer.clone())
		}
	}
	return out
}

// FireDue emits due inbox events and removes or advances their timers.
// The event's dedupe key is derived from the timer id, so a crash between
// appending the event and saving the timer file cannot fire it twice.
func (t *Timers) FireDue(now time.Time, in *Inbox) ([]Timer, error) {
	if in == nil {
		return nil, errors.New("bot: missing inbox")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var fired []Timer
	changed := false
	remaining := make([]Timer, 0, len(t.timers))
	for _, timer := range t.timers {
		if timer.FireAt.After(now) {
			remaining = append(remaining, timer)
			continue
		}
		var next time.Time
		var payload json.RawMessage
		var err error
		at := now
		eventType := timer.EventType
		if timer.Cron != nil {
			schedule, parseErr := cron.Parse(timer.Cron.Expression, timer.Cron.Zone)
			if parseErr != nil {
				return nil, parseErr
			}
			next = schedule.Next(now)
			// Skip stale times from before startup. Keep one occurrence if a
			// running bot was busy, and resume the regular cadence afterward.
			if t.openedAt.Sub(timer.FireAt) >= time.Minute {
				changed = true
				if !next.IsZero() {
					timer.FireAt = next
					remaining = append(remaining, timer)
				}
				continue
			}
			payload, err = json.Marshal(CronEvent{
				TimerID: timer.ID, ScheduledAt: timer.FireAt.UTC(),
				Zone: timer.Cron.Zone, Title: timer.Cron.Title, Instruction: timer.Cron.Instruction,
			})
			eventType = CronEventType
			at = timer.FireAt
		} else {
			payload, err = json.Marshal(timerEventPayload{TimerID: timer.ID, Payload: timer.Payload})
			if eventType == "" {
				eventType = timerEventType
			}
		}
		if err != nil {
			remaining = append(remaining, timer)
			continue
		}
		event := Event{
			Type:      eventType,
			ChatID:    timer.ChatID,
			Payload:   payload,
			At:        at,
			DedupeKey: fmt.Sprintf("timer:%s:%d", timer.ID, timer.FireAt.UnixNano()),
			State:     "due",
		}
		if _, _, err := in.Append(event); err != nil {
			remaining = append(remaining, timer)
			continue
		}
		fired = append(fired, timer.clone())
		changed = true
		if !next.IsZero() {
			timer.FireAt = next
			remaining = append(remaining, timer)
		}
	}
	if changed {
		old := t.timers
		t.timers = remaining
		t.sortLocked()
		if err := t.saveLocked(); err != nil {
			t.timers = old
			return nil, err
		}
	}
	return fired, nil
}
