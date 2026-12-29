package bot

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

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

const TypeAnomaly = "anomaly"

func DedupeKey(chatID, turnID, state string) string {
	return strings.Join([]string{chatID, turnID, state}, "\x1f")
}

func (e Event) Key() string {
	if e.DedupeKey != "" {
		return e.DedupeKey
	}
	if e.ChatID == "" && e.TurnID == "" && e.State == "" {
		return ""
	}
	return DedupeKey(e.ChatID, e.TurnID, e.State)
}

func (e Event) Clone() Event {
	if e.Payload != nil {
		e.Payload = append(json.RawMessage(nil), e.Payload...)
	}
	return e
}

type EventGroup struct {
	ChatID string  `json:"chat_id,omitempty"`
	Events []Event `json:"events"`
}

func (g EventGroup) Len() int { return len(g.Events) }

type RunRequest struct {
	ID        string       `json:"id"`
	Groups    []EventGroup `json:"groups"`
	StartedAt time.Time    `json:"started_at"`
}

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

func (r RunRequest) EventIDs() []string {
	events := r.Events()
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	return ids
}

type SilenceReason string

const (
	SilenceNothingToAdd   SilenceReason = "nothing_to_add"
	SilenceNotForMe       SilenceReason = "not_for_me"
	SilenceAskedToBeQuiet SilenceReason = "asked_to_be_quiet"
	SilenceHoldingUpdates SilenceReason = "holding_updates"

	HoldTimerID        = "hold-flush"
	HoldFlushEventType = "timer.hold_flush"
	HoldFlushDelay     = 10 * time.Minute
)

func NormalizeSilenceReason(raw string) SilenceReason {
	switch SilenceReason(strings.ToLower(strings.TrimSpace(raw))) {
	case SilenceNothingToAdd:
		return SilenceNothingToAdd
	case SilenceNotForMe:
		return SilenceNotForMe
	case SilenceAskedToBeQuiet:
		return SilenceAskedToBeQuiet
	case SilenceHoldingUpdates:
		return SilenceHoldingUpdates
	default:
		return ""
	}
}

type RunResult struct {
	SessionID string        `json:"session_id,omitempty"`
	Summary   string        `json:"summary,omitempty"`
	Silence   SilenceReason `json:"silence,omitempty"`
	HoldNote  string        `json:"hold_note,omitempty"`
}

const (
	RunStatusRunning     = "running"
	RunStatusCompleted   = "completed"
	RunStatusFailed      = "failed"
	RunStatusInterrupted = "interrupted"
)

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

type MessageClass string

const (
	ClassWaiting MessageClass = "waiting"

	ClassAnomaly MessageClass = "anomaly"

	ClassProgress MessageClass = "progress"

	ClassDone MessageClass = "done"

	ClassInfo MessageClass = "info"
)

func (c MessageClass) valid() bool {
	switch c {
	case ClassWaiting, ClassAnomaly, ClassProgress, ClassDone, ClassInfo:
		return true
	}
	return false
}

type ProactiveLevel string

const (
	ProactiveQuiet ProactiveLevel = "quiet"

	ProactiveNormal ProactiveLevel = "normal"

	ProactiveActive ProactiveLevel = "active"
)

func (p ProactiveLevel) valid() bool {
	switch p {
	case ProactiveQuiet, ProactiveNormal, ProactiveActive:
		return true
	}
	return false
}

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
