package app

import (
	"strings"
	"time"

	"jijm/internal/hostcore"
	"jijm/internal/remote"
)

type (
	chatAgentStatus   = remote.ChatAgentStatus
	chatAgentActivity = remote.ChatActivity
)

const (
	chatActivityLoop       = remote.ChatActivityLoop
	chatActivityTodo       = remote.ChatActivityTodo
	chatActivityTask       = remote.ChatActivityTask
	chatActivityPending    = remote.ChatActivityPending
	chatActivityRunning    = remote.ChatActivityRunning
	chatActivityDone       = remote.ChatActivityDone
	chatActivityFailed     = remote.ChatActivityFailed
	chatActivityCancelled  = remote.ChatActivityCancelled
	chatActivitySourceHost = remote.ChatActivitySourceHost
)

func chatActivityEmpty(st chatAgentStatus) bool { return remote.ChatActivityEmpty(st) }

type chatAgentStatusState struct {
	tracker  hostcore.AgentStatusTracker
	remote   *remote.ChatAgentStatus
	expanded bool
}

type chatAgentStatusSnapshot struct {
	chatID   string
	engine   string
	expanded bool
	busy     bool
	status   remote.ChatAgentStatus
}

func applyRemoteChatAgentStatus(l *remoteChatLink, st remote.ChatAgentStatus) {
	if l == nil || st.ChatID == "" || st.ChatID != l.chatID {
		return
	}
	c := l.app.chatByID(st.ChatID)

	if c == nil || l.app.chatHostID(c) != l.record.HostID {
		return
	}
	if prev := c.agentStatus.remote; prev != nil && st.Version > 0 && prev.Version > 0 && st.Version < prev.Version {
		return
	}
	if remote.ChatActivityEmpty(st) {
		c.agentStatus.remote = nil
		c.agentStatus.expanded = false
	} else {
		copied := st
		c.agentStatus.remote = &copied
	}
	l.app.publishUI()
}

func (a *App) activeChatAgentStatus(c *chatState, now time.Time) remote.ChatAgentStatus {
	if c == nil {
		return remote.ChatAgentStatus{}
	}
	if a.chatIsRemote(c) {
		if c.agentStatus.remote == nil {
			return remote.ChatAgentStatus{ChatID: c.meta.ID}
		}
		return pruneExpiredActivities(*c.agentStatus.remote, now)
	}
	engineSide := c.agentStatus.tracker.Snapshot(c.meta.ID, now)
	return remote.ChatAgentStatus{
		ChatID:     c.meta.ID,
		Version:    engineSide.Version,
		Activities: hostcore.MergeActivities(engineSide.Activities, hostcore.HostActivities(a.chatRunsFor(c.meta.ID), c.meta.ID, now)),
	}
}

func pruneExpiredActivities(st remote.ChatAgentStatus, now time.Time) remote.ChatAgentStatus {
	nowMs := now.UnixMilli()
	kept := make([]remote.ChatActivity, 0, len(st.Activities))
	for _, a := range st.Activities {
		if a.ExpiresAtMs > 0 && nowMs > a.ExpiresAtMs+30_000 {
			continue
		}
		kept = append(kept, a)
	}
	st.Activities = kept
	if len(st.Activities) == 0 {
		st.Activities = nil
	}
	return st
}

type activityCounts struct {
	loops     int
	todos     int
	todosDone int
	tasks     int
	running   int
}

func countActivities(st remote.ChatAgentStatus) activityCounts {
	var counts activityCounts
	for _, a := range st.Activities {
		switch a.Kind {
		case remote.ChatActivityLoop:
			counts.loops++
		case remote.ChatActivityTodo:
			counts.todos++
			if a.Status == remote.ChatActivityDone {
				counts.todosDone++
			}
		case remote.ChatActivityTask:
			counts.tasks++
			if a.Status == remote.ChatActivityRunning {
				counts.running++
			}
		}
	}
	return counts
}

func (a *App) sendAgentStatusInstruction(chat *chatState, instruction string) {
	if chat == nil || strings.TrimSpace(instruction) == "" {
		return
	}
	if ready, note := a.composerSendReady(chat); !ready {
		a.notify(note, true)
		return
	}
	a.chatSessionFor(chat).Send(instruction, nil, nil)
	a.publishUI()
}

func formatAgentEngineLabel(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "claude":
		return "Claude Code"
	case "agy":
		return "AGY"
	case "codex":
		return "Codex"
	case "pi":
		return "Pi"
	default:
		return id
	}
}
