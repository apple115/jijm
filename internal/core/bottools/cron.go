package bottools

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"jijm/internal/bot"
)

type CronResult struct {
	ID string `json:"id"`
	bot.CronSchedule
	Next time.Time `json:"next"`
}

func cronResult(timer bot.Timer) CronResult {
	return CronResult{ID: timer.ID, CronSchedule: *timer.Cron, Next: timer.FireAt.UTC()}
}

// Cron operates on the calling bot's timer store. The caller supplies the
// store and chat identity after resolving the tool scope.
func Cron(timers *bot.Timers, chatID string, raw json.RawMessage) (any, error) {
	var args struct {
		Action string `json:"action"`
		ID     string `json:"id"`
		bot.CronSchedule
	}
	if err := DecodeArgs(raw, &args); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(args.ID)
	switch strings.TrimSpace(args.Action) {
	case "list":
		rules := []CronResult{}
		for _, timer := range timers.All() {
			if timer.Cron != nil {
				rules = append(rules, cronResult(timer))
			}
		}
		return rules, nil
	case "save":
		timer, err := timers.SaveCron(id, chatID, args.CronSchedule)
		if err != nil {
			return nil, err
		}
		return cronResult(timer), nil
	case "cancel":
		removed, err := timers.CancelCron(id)
		if err != nil {
			return nil, err
		}
		if !removed {
			return nil, fmt.Errorf("cron rule %q not found", id)
		}
		return map[string]string{"id": id}, nil
	default:
		return nil, fmt.Errorf("%w: cron action must be list, save or cancel", ErrPolicy)
	}
}
