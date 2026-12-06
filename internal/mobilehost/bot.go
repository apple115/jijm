package mobilehost

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

var _ remote.BotBackend = (*BotReadBackend)(nil)

type BotReadBackend struct {
	Project func(projectID string) (core.Project, bool)
	Chats   func() []core.BoardChat
	Runs    func() []core.BoardRun
	Memory  func() (*memory.Store, error)
}

func (b *BotReadBackend) scope(projectID, botID string) (string, string, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || b.Project == nil {
		return "", "", remote.ErrUnknownProject
	}
	project, ok := b.Project(projectID)
	if !ok {
		return "", "", remote.ErrUnknownProject
	}
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	if _, ok := botByKeyFold(project, botID); !ok {
		return "", "", remote.ErrUnknownProject
	}
	return projectID, botID, nil
}

func botByKeyFold(project core.Project, key string) (core.Bot, bool) {
	key = core.NormalizeChatRef(key)
	if key == "" {
		return core.Bot{}, false
	}
	for _, bot := range core.ProjectBots(project) {
		if core.NormalizeChatRef(bot.Key()) == key {
			return bot, true
		}
	}
	return core.Bot{}, false
}

func botFlag(botID []string) string {
	if len(botID) == 0 {
		return ""
	}
	return botID[0]
}

func (b *BotReadBackend) BotBoard(projectID string, botID ...string) (remote.BotBoardResult, error) {
	projectID, resolvedBotID, err := b.scope(projectID, botFlag(botID))
	if err != nil {
		return remote.BotBoardResult{}, err
	}
	var chats []core.BoardChat
	if b.Chats != nil {
		chats = b.Chats()
	}
	var runs []core.BoardRun
	if b.Runs != nil {
		runs = b.Runs()
	}
	board := core.BuildBoard(projectID, resolvedBotID, chats, runs)
	result := remote.BotBoardResult{
		ProjectID: projectID,
		Groups:    make([]remote.BotBoardGroup, 0, len(board.Groups)),
	}
	for _, group := range board.Groups {
		rows := make([]remote.BotBoardRow, 0, len(group.Rows))
		for _, row := range group.Rows {
			rows = append(rows, remote.BotBoardRow{
				ChatID:         row.ChatID,
				Title:          row.Title,
				Status:         row.Status,
				LastActivityMS: row.LastActivity,
			})
		}
		result.Groups = append(result.Groups, remote.BotBoardGroup{
			Key:   group.Key,
			Title: group.Title,
			Rows:  rows,
		})
	}
	return result, nil
}

func (b *BotReadBackend) BotGoals(projectID string, botID ...string) (remote.BotGoalsResult, error) {
	projectID, resolvedBotID, err := b.scope(projectID, botFlag(botID))
	if err != nil {
		return remote.BotGoalsResult{}, err
	}
	store, err := b.memoryStore()
	if err != nil {
		return remote.BotGoalsResult{}, err
	}
	goals, err := store.Goals(projectID, resolvedBotID)
	if err != nil {
		return remote.BotGoalsResult{}, err
	}
	sortBotGoals(goals)
	return remote.BotGoalsResult{ProjectID: projectID, Goals: botGoalDTOs(goals)}, nil
}

func (b *BotReadBackend) BotMemory(projectID string, botID ...string) (remote.BotMemoryResult, error) {
	projectID, resolvedBotID, err := b.scope(projectID, botFlag(botID))
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	store, err := b.memoryStore()
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	projectEntries, err := store.ListEntries(memory.ScopeProject, projectID, resolvedBotID)
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	sharedEntries, err := store.ListEntries(memory.ScopeProjectShared, projectID, "")
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	globalEntries, err := store.ListEntries(memory.ScopeGlobal, "", "")
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	entries := make([]memory.Entry, 0, len(projectEntries)+len(sharedEntries)+len(globalEntries))
	entries = append(entries, projectEntries...)
	entries = append(entries, sharedEntries...)
	for _, entry := range globalEntries {
		if entry.IsBehavior() {
			entries = append(entries, entry)
		}
	}
	sortBotMemoryEntries(entries)

	goals, err := store.Goals(projectID, resolvedBotID)
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	sortBotGoals(goals)

	pending, err := store.Pending(projectID, resolvedBotID)
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	tombstones, err := store.Tombstones()
	if err != nil {
		return remote.BotMemoryResult{}, err
	}

	result := remote.BotMemoryResult{
		ProjectID:  projectID,
		Entries:    make([]remote.BotMemoryEntry, 0, len(entries)),
		Goals:      botGoalDTOs(goals),
		Pending:    make([]remote.BotMemoryPending, 0, len(pending)),
		Tombstones: make([]remote.BotMemoryTombstone, 0, len(tombstones)),
	}
	for _, entry := range entries {
		result.Entries = append(result.Entries, remote.BotMemoryEntry{
			ID:        entry.ID,
			Scope:     string(entry.Scope),
			Kind:      string(entry.Kind),
			Body:      entry.Body,
			Source:    entry.Source,
			Tags:      append([]string(nil), entry.Tags...),
			Active:    entry.Active(),
			Core:      entry.IsBehavior(),
			Fact:      entry.IsFact(),
			UpdatedMS: botTimeMS(entry.Updated),
		})
	}
	for i, candidate := range pending {
		result.Pending = append(result.Pending, remote.BotMemoryPending{
			ID:        botPendingID(i),
			Scope:     string(memory.ScopeProject),
			Kind:      string(candidate.Kind),
			Body:      candidate.Body,
			CreatedMS: botTimeMS(candidate.Created),
		})
	}
	for _, tombstone := range tombstones {
		if !botTombstoneBelongsTo(tombstone, projectID, resolvedBotID) {
			continue
		}
		result.Tombstones = append(result.Tombstones, remote.BotMemoryTombstone{
			ID:        tombstone.ID,
			Body:      botTombstoneBody(tombstone),
			DeletedMS: botTimeMS(tombstone.DeletedAt),
		})
	}
	return result, nil
}

func (b *BotReadBackend) memoryStore() (*memory.Store, error) {
	if b.Memory == nil {
		return nil, errors.New("mobilehost: bot memory is not configured")
	}
	return b.Memory()
}

func botGoalDTOs(goals []memory.Goal) []remote.BotGoal {
	out := make([]remote.BotGoal, 0, len(goals))
	for _, goal := range goals {
		dto := remote.BotGoal{
			ID:       goal.ID,
			Title:    goal.Title,
			Status:   string(goal.Status),
			Plan:     make([]remote.BotGoalStep, 0, len(goal.Plan)),
			Progress: make([]remote.BotGoalProgress, 0, len(goal.Progress)),
			Chats:    append([]string(nil), goal.Chats...),
			Runs:     append([]string(nil), goal.Runs...),
		}
		if dto.Chats == nil {
			dto.Chats = []string{}
		}
		if dto.Runs == nil {
			dto.Runs = []string{}
		}
		if !goal.Updated.IsZero() {
			dto.UpdatedMS = botTimeMS(goal.Updated)
		}
		for _, step := range goal.Plan {
			dto.Plan = append(dto.Plan, remote.BotGoalStep{Text: step.Text, Done: step.Done})
		}
		for _, progress := range goal.Progress {
			entry := remote.BotGoalProgress{Conclusion: progress.Conclusion}
			entry.AtMS = botTimeMS(progress.At)
			dto.Progress = append(dto.Progress, entry)
		}
		out = append(out, dto)
	}
	return out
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

func sortBotGoals(goals []memory.Goal) {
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

func sortBotMemoryEntries(entries []memory.Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		if !left.Updated.Equal(right.Updated) {
			return left.Updated.After(right.Updated)
		}
		return left.ID < right.ID
	})
}

func botPendingID(index int) string {
	return "pending-" + strconv.Itoa(index+1)
}

func botTimeMS(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

func botTombstoneBody(tombstone memory.Tombstone) string {
	if reason := strings.TrimSpace(tombstone.Reason); reason != "" {
		return reason
	}
	if kind := strings.TrimSpace(string(tombstone.Kind)); kind != "" {
		return kind + "（已删除）"
	}
	return "已删除"
}

func botTombstoneBelongsTo(tombstone memory.Tombstone, projectID, botID string) bool {
	projectID = strings.TrimSpace(projectID)
	switch tombstone.Scope {
	case memory.ScopeProject:
		return strings.TrimSpace(tombstone.ProjectID) == projectID &&
			normalizeBotScope(projectID, tombstone.BotID) == normalizeBotScope(projectID, botID)
	case memory.ScopeGlobal:
		return true
	}
	return strings.TrimSpace(tombstone.ProjectID) == projectID &&
		normalizeBotScope(projectID, tombstone.BotID) == normalizeBotScope(projectID, botID)
}

func normalizeBotScope(projectID, botID string) string {
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" || botID == core.NormalizeChatRef(projectID) {
		return ""
	}
	return botID
}
