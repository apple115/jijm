package bot

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/cron"
)

const (
	CronEventType   = "timer.cron"
	cronTimerPrefix = "cron-"
)

type CronSchedule struct {
	Title       string `json:"title"`
	Expression  string `json:"expression"`
	Zone        string `json:"zone"`
	Instruction string `json:"instruction"`
}

type CronEvent struct {
	TimerID     string    `json:"timer_id"`
	ScheduledAt time.Time `json:"scheduled_at"`
	Zone        string    `json:"zone"`
	Title       string    `json:"title"`
	Instruction string    `json:"instruction"`
}

// SaveCron creates a rule or replaces an existing rule belonging to this bot.
func (t *Timers) SaveCron(id, chatID string, spec CronSchedule) (Timer, error) {
	spec.Title = strings.TrimSpace(spec.Title)
	spec.Instruction = strings.TrimSpace(spec.Instruction)
	spec.Expression = strings.Join(strings.Fields(spec.Expression), " ")
	spec.Zone = strings.TrimSpace(spec.Zone)
	if spec.Title == "" || utf8.RuneCountInString(spec.Title) > 64 {
		return Timer{}, fmt.Errorf("cron title must contain 1 to 64 characters")
	}
	if spec.Instruction == "" || utf8.RuneCountInString(spec.Instruction) > 2000 {
		return Timer{}, fmt.Errorf("cron instruction must contain 1 to 2000 characters")
	}
	schedule, err := cron.Parse(spec.Expression, spec.Zone)
	if err != nil {
		return Timer{}, err
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock.Now()
	next := schedule.Next(now)
	if next.IsZero() {
		return Timer{}, fmt.Errorf("cron expression and zone have no upcoming occurrence")
	}
	if id == "" {
		id = eventID("cron", now, runtimeSeq.Add(1))
	} else {
		found := false
		for _, existing := range t.timers {
			if existing.ID == id && existing.Cron != nil {
				found = true
				break
			}
		}
		if !found {
			return Timer{}, fmt.Errorf("cron rule %q not found", id)
		}
	}
	return t.upsertLocked(Timer{ID: id, ChatID: chatID, FireAt: next, EventType: CronEventType, Cron: &spec})
}

func (t *Timers) CancelCron(id string) (bool, error) {
	if !strings.HasPrefix(id, cronTimerPrefix) {
		return false, nil
	}
	return t.Cancel(id)
}
