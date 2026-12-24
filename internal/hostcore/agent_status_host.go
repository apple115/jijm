package hostcore

import (
	"sort"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
)

func HostActivities(runs []core.Run, chatID string, _ time.Time) []model.ChatActivity {
	if chatID == "" {
		return nil
	}
	out := make([]model.ChatActivity, 0, len(runs))
	for _, run := range runs {
		if run.ChatID != chatID {
			continue
		}
		out = append(out, hostActivity(run))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			return out[i].Status == model.ChatActivityRunning
		}
		return out[i].CreatedAtMs < out[j].CreatedAtMs
	})
	return out
}

func hostActivity(run core.Run) model.ChatActivity {
	activity := model.ChatActivity{
		ID:          run.ID,
		Kind:        model.ChatActivityTask,
		Tool:        "hc",
		Status:      hostActivityStatus(run),
		Source:      model.ChatActivitySourceHost,
		Title:       truncateAgentSummary(run.Title(), 80),
		Detail:      hostActivityDetail(run),
		CreatedAtMs: int64(run.CreatedMS),
	}
	if run.State == "live" {
		activity.Stop = &model.ChatStop{Tool: "hc", ID: run.Terminal}
	}
	return activity
}

func hostActivityStatus(run core.Run) string {
	switch run.State {
	case "live":
		return model.ChatActivityRunning
	case "lost", "removed":
		return model.ChatActivityCancelled
	case "finished":
		switch strings.ToLower(strings.TrimSpace(run.Status)) {
		case "error", "failed":
			return model.ChatActivityFailed
		}
		return model.ChatActivityDone
	default:
		return model.ChatActivityDone
	}
}

func hostActivityDetail(run core.Run) string {
	parts := make([]string, 0, 3)
	if run.Kind != "" {
		parts = append(parts, run.Kind)
	}
	if run.Terminal != "" {
		parts = append(parts, run.Terminal)
	}
	if msg := strings.Join(strings.Fields(run.StatusMsg), " "); msg != "" {
		parts = append(parts, truncateAgentSummary(msg, 80))
	}
	return strings.Join(parts, " · ")
}

func MergeActivities(engineSide, hostSide []model.ChatActivity) []model.ChatActivity {
	if len(hostSide) == 0 {
		return engineSide
	}
	if len(engineSide) == 0 {
		return hostSide
	}
	merged := make([]model.ChatActivity, 0, len(engineSide)+len(hostSide))
	running := 0
	for _, a := range engineSide {
		if a.Status != model.ChatActivityRunning {
			break
		}
		running++
	}
	merged = append(merged, engineSide[:running]...)
	merged = append(merged, hostSide...)
	merged = append(merged, engineSide[running:]...)
	return merged
}
