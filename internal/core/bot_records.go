package core

import (
	"sort"
	"strings"

	"jijm/internal/memory"
)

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

var botGoalStatusOrder = map[memory.GoalStatus]int{
	memory.GoalActive:  0,
	memory.GoalPaused:  1,
	memory.GoalDone:    2,
	memory.GoalDropped: 3,
}

func botGoalStatusRank(status memory.GoalStatus) int {
	if rank, ok := botGoalStatusOrder[status]; ok {
		return rank
	}
	return len(botGoalStatusOrder)
}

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

func BotTombstoneBelongsTo(tombstone memory.Tombstone, projectID, botID string) bool {
	projectID = strings.TrimSpace(projectID)
	switch tombstone.Scope {
	case memory.ScopeProject:
		return strings.TrimSpace(tombstone.ProjectID) == projectID &&
			NormalizeBotScope(projectID, tombstone.BotID) == NormalizeBotScope(projectID, botID)
	case memory.ScopeGlobal:
		return true
	}

	return strings.TrimSpace(tombstone.ProjectID) == projectID &&
		NormalizeBotScope(projectID, tombstone.BotID) == NormalizeBotScope(projectID, botID)
}

func NormalizeBotScope(projectID, botID string) string {
	projectID = strings.TrimSpace(projectID)
	botID = NormalizeChatRef(botID)
	if botID == "" || botID == NormalizeChatRef(projectID) {
		return ""
	}
	return botID
}
