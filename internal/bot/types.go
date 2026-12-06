package bot

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Event is one durable inbox record. It is the only shape that reaches a run.
// TurnID is optional; it is the middle component of the dedupe key described
// by the design (chat id + turn id + state).
type Event struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	ChatID    string          `json:"chat_id,omitempty"`
	TurnID    string          `json:"turn_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	At        time.Time       `json:"at"`
	DedupeKey string          `json:"dedupe_key,omitempty"`
	State     string          `json:"state,omitempty"`
}

// TypeAnomaly is appended by the inbox when an event exhausts its retries.
const TypeAnomaly = "anomaly"

// DedupeKey builds the stable key for a state change: chat id, turn id and
// state. Sources should use this rather than inventing their own keys.
func DedupeKey(chatID, turnID, state string) string {
	return strings.Join([]string{chatID, turnID, state}, "\x1f")
}

// Key returns the event's explicit dedupe key, or derives one from its chat,
// turn and state. An event without any of those components is never deduped.
func (e Event) Key() string {
	if e.DedupeKey != "" {
		return e.DedupeKey
	}
	if e.ChatID == "" && e.TurnID == "" && e.State == "" {
		return ""
	}
	return DedupeKey(e.ChatID, e.TurnID, e.State)
}

// Clone returns a copy with its payload detached from the caller's buffer.
func (e Event) Clone() Event {
	if e.Payload != nil {
		e.Payload = append(json.RawMessage(nil), e.Payload...)
	}
	return e
}

// EventGroup is a run of consecutive events for one chat. Events without a
// chat id are never merged with anything.
type EventGroup struct {
	ChatID string  `json:"chat_id,omitempty"`
	Events []Event `json:"events"`
}

// Len returns the number of raw events in the group.
func (g EventGroup) Len() int { return len(g.Events) }

// RunRequest is what a Runner receives. Groups preserve inbox order and
// merge consecutive events for the same chat.
type RunRequest struct {
	ID        string       `json:"id"`
	Groups    []EventGroup `json:"groups"`
	StartedAt time.Time    `json:"started_at"`
}

// Events flattens the groups in inbox order.
func (r RunRequest) Events() []Event {
	n := 0
	for _, g := range r.Groups {
		n += len(g.Events)
	}
	out := make([]Event, 0, n)
	for _, g := range r.Groups {
		out = append(out, g.Events...)
	}
	return out
}

// EventIDs returns the ids of every event in the request, in inbox order.
func (r RunRequest) EventIDs() []string {
	events := r.Events()
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	return ids
}

// RunResult is the caller's report for a completed run. SessionID is carried
// into the run record so the app can resume a bot chat session after a restart
// or a deferred permission.
type RunResult struct {
	SessionID string `json:"session_id,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

// Run statuses recorded before and after a run.
const (
	RunStatusRunning     = "running"
	RunStatusCompleted   = "completed"
	RunStatusFailed      = "failed"
	RunStatusInterrupted = "interrupted"
)

// RunRecord is the durable before/after record of one run. A run is written
// with RunStatusRunning before the Runner is called and appended again with a
// terminal status afterwards. Readers keep the last record for an id.
type RunRecord struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	EventIDs   []string   `json:"event_ids,omitempty"`
	ChatIDs    []string   `json:"chat_ids,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	SessionID  string     `json:"session_id,omitempty"`
	Summary    string     `json:"summary,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// MessageClass is the reason a bot wants to speak. It also names the board
// group a message belongs to.
type MessageClass string

const (
	// ClassWaiting is the "waiting for you" board group (decision or approval).
	ClassWaiting MessageClass = "waiting"
	// ClassAnomaly is the "anomaly" board group.
	ClassAnomaly MessageClass = "anomaly"
	// ClassProgress is the "in progress" board group.
	ClassProgress MessageClass = "progress"
	// ClassDone is the "done" board group.
	ClassDone MessageClass = "done"
	// ClassInfo carries a note that is useful in the bot chat but not a state.
	ClassInfo MessageClass = "info"
)

func (c MessageClass) valid() bool {
	switch c {
	case ClassWaiting, ClassAnomaly, ClassProgress, ClassDone, ClassInfo:
		return true
	}
	return false
}

// ProactiveLevel controls which classes are allowed to notify the user.
type ProactiveLevel string

const (
	// ProactiveQuiet is the v1 default: only waiting and anomaly notify.
	ProactiveQuiet ProactiveLevel = "quiet"
	// ProactiveNormal also notifies completion and blocked work.
	ProactiveNormal ProactiveLevel = "normal"
	// ProactiveActive also notifies progress and informational messages.
	ProactiveActive ProactiveLevel = "active"
)

func (p ProactiveLevel) valid() bool {
	switch p {
	case ProactiveQuiet, ProactiveNormal, ProactiveActive:
		return true
	}
	return false
}

// ShouldNotify is the pure quiet policy. A false result means the message is
// still recorded on the board but must not become a notification.
func ShouldNotify(class MessageClass, level ProactiveLevel) bool {
	if !class.valid() {
		return false
	}
	if !level.valid() {
		level = ProactiveQuiet
	}
	switch level {
	case ProactiveActive:
		return true
	case ProactiveNormal:
		return class == ClassWaiting || class == ClassAnomaly || class == ClassDone
	default:
		return class == ClassWaiting || class == ClassAnomaly
	}
}

// Outbound is one message queued for delivery. IDs and timestamps are filled
// in by Outbox when the caller leaves them empty. Revision changes whenever a
// queued message is merged, which lets a dispatch commit only the snapshot it
// actually sent.
type Outbound struct {
	ID        string          `json:"id"`
	ChatID    string          `json:"chat_id,omitempty"`
	Class     MessageClass    `json:"class"`
	Text      string          `json:"text"`
	Reason    string          `json:"reason,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	Merged    int             `json:"merged,omitempty"`
	Revision  int             `json:"revision,omitempty"`
}

func (m Outbound) clone() Outbound {
	if m.Payload != nil {
		m.Payload = append(json.RawMessage(nil), m.Payload...)
	}
	return m
}

func outboundKey(m Outbound) string {
	return strings.Join([]string{string(m.Class), m.ChatID}, "\x1f")
}

// Timer is a persisted wake-up. Both one-shot and recurring timers emit inbox events.
type Timer struct {
	Cron      *CronSchedule   `json:"cron,omitempty"`
	ID        string          `json:"id"`
	ChatID    string          `json:"chat_id,omitempty"`
	EventType string          `json:"event_type"`
	FireAt    time.Time       `json:"fire_at"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

func (t Timer) clone() Timer {
	if t.Cron != nil {
		cron := *t.Cron
		t.Cron = &cron
	}
	if t.Payload != nil {
		t.Payload = append(json.RawMessage(nil), t.Payload...)
	}
	return t
}

func eventID(prefix string, now time.Time, seq uint64) string {
	return fmt.Sprintf("%s-%d-%d", prefix, now.UnixNano(), seq)
}
