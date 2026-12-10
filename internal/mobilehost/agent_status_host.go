package mobilehost

import (
	"sort"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

// A chat's hc workers answer the same question the engine's own activities
// do: what is running for me without me. They are projected here, from the
// terminal snapshot the host already keeps, and merged with the engine's half
// only when a snapshot is assembled — the two writers never share state.
func HostActivities(runs []core.Run, chatID string, _ time.Time) []remote.ChatActivity {
	if chatID == "" {
		return nil
	}
	out := make([]remote.ChatActivity, 0, len(runs))
	for _, run := range runs {
		if run.ChatID != chatID {
			continue
		}
		out = append(out, hostActivity(run))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			return out[i].Status == remote.ChatActivityRunning
		}
		return out[i].CreatedAtMs < out[j].CreatedAtMs
	})
	return out
}

func hostActivity(run core.Run) remote.ChatActivity {
	activity := remote.ChatActivity{
		ID:          run.ID,
		Kind:        remote.ChatActivityTask,
		Tool:        "hc",
		Status:      hostActivityStatus(run),
		Source:      remote.ChatActivitySourceHost,
		Title:       truncateAgentSummary(run.Title(), 80),
		Detail:      hostActivityDetail(run),
		CreatedAtMs: int64(run.CreatedMS),
	}
	if run.State == "live" {
		activity.Stop = &remote.ChatStop{Tool: "hc", ID: run.Terminal}
	}
	return activity
}

func hostActivityStatus(run core.Run) string {
	switch run.State {
	case "live":
		return remote.ChatActivityRunning
	case "lost", "removed":
		return remote.ChatActivityCancelled
	case "finished":
		switch strings.ToLower(strings.TrimSpace(run.Status)) {
		case "error", "failed":
			return remote.ChatActivityFailed
		}
		return remote.ChatActivityDone
	default:
		return remote.ChatActivityDone
	}
}

// hostActivityDetail keeps what the worker line used to say: what kind of
// agent it is, its address, and its own words when it has any.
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

// MergeActivities folds the host's rows into the engine's projection: running
// work reads first, then scheduled loops and the plan, and finished work
// sinks to the end. The engine side is already in that order, so only its
// running head is split around the host's running rows.
func MergeActivities(engineSide, hostSide []remote.ChatActivity) []remote.ChatActivity {
	if len(hostSide) == 0 {
		return engineSide
	}
	if len(engineSide) == 0 {
		return hostSide
	}
	merged := make([]remote.ChatActivity, 0, len(engineSide)+len(hostSide))
	running := 0
	for _, a := range engineSide {
		if a.Status != remote.ChatActivityRunning {
			break
		}
		running++
	}
	merged = append(merged, engineSide[:running]...)
	merged = append(merged, hostSide...)
	merged = append(merged, engineSide[running:]...)
	return merged
}
