package core

import (
	"sort"
	"strings"

	"jijm/internal/memory"
)

// FindBot resolves one record of a project by its Key, ignoring case. It is the
// lookup behind a chat's BotID and a host's bot request, so a hand-edited
// upper-case id still finds its record.
func FindBot(project Project, key string) (Bot, bool) {
	key = NormalizeChatRef(key)
	if key == "" {
		return Bot{}, false
	}
	for _, bot := range ProjectBots(project) {
		if NormalizeChatRef(bot.Key()) == key {
			return bot, true
		}
	}
	return Bot{}, false
}

// botGoalStatusOrder puts the goals still being pursued first, then the paused,
// the done and the dropped ones.
var botGoalStatusOrder = map[memory.GoalStatus]int{
	memory.GoalActive:  0,
	memory.GoalPaused:  1,
	memory.GoalDone:    2,
	memory.GoalDropped: 3,
}

// botGoalStatusRank places a known status; an unknown one sorts after every
// status the order names instead of masquerading as active.
func botGoalStatusRank(status memory.GoalStatus) int {
	if rank, ok := botGoalStatusOrder[status]; ok {
		return rank
	}
	return len(botGoalStatusOrder)
}

// SortBotGoals orders goals for display: active first, newest update first
// inside a status, id as the final deterministic tie-break.
func SortBotGoals(goals []memory.Goal) {
	sort.SliceStable(goals, func(i, j int) bool {
		left, right := goals[i], goals[j]
		l, r := botGoalStatusRank(left.Status), botGoalStatusRank(right.Status)
		if l != r {
			return l < r
		}
		if !left.Updated.Equal(right.Updated) {
			return left.Updated.After(right.Updated)
		}
		return left.ID < right.ID
	})
}

// BotTombstoneBelongsTo reports whether a deletion record is part of one bot's
// memory view: the records of (project, bot) and the global ones. A tombstone
// with no bot id was written before per-bot memory, so it belongs to the
// primary bot and a new bot never sees it.
func BotTombstoneBelongsTo(tombstone memory.Tombstone, projectID, botID string) bool {
	projectID = strings.TrimSpace(projectID)
	switch tombstone.Scope {
	case memory.ScopeProject:
		return strings.TrimSpace(tombstone.ProjectID) == projectID &&
			NormalizeBotScope(projectID, tombstone.BotID) == NormalizeBotScope(projectID, botID)
	case memory.ScopeGlobal:
		return true
	}
	// A record written before the scope field still names its project.
	return strings.TrimSpace(tombstone.ProjectID) == projectID &&
		NormalizeBotScope(projectID, tombstone.BotID) == NormalizeBotScope(projectID, botID)
}

// NormalizeBotScope collapses the primary bot to one representation: an empty
// id, or the project's own id, means the primary and keeps the legacy paths.
func NormalizeBotScope(projectID, botID string) string {
	projectID = strings.TrimSpace(projectID)
	botID = NormalizeChatRef(botID)
	if botID == "" || botID == NormalizeChatRef(projectID) {
		return ""
	}
	return botID
}
