package hostcore

import (
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
	"jijm/internal/model"
)

var _ core.BotBackend = (*BotReadBackend)(nil)

type BotReadBackend struct {
	Project  func(projectID string) (core.Project, bool)
	Projects func() []core.Project
	Chats    func() []core.BoardChat
	Runs     func() []core.BoardRun
	Memory   func() (*memory.Store, error)
}

func (b *BotReadBackend) scope(projectID, botID string) (string, string, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || b.Project == nil {
		return "", "", model.ErrUnknownProject
	}
	project, ok := b.Project(projectID)
	if !ok {
		return "", "", model.ErrUnknownProject
	}
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
		if bots := core.ProjectBots(project); project.BotHome && len(bots) == 1 {
			botID = core.NormalizeChatRef(bots[0].Key())
		}
	}
	if _, ok := botByKeyFold(project, botID); !ok {
		return "", "", model.ErrUnknownProject
	}
	return projectID, botID, nil
}

// botByKeyFold resolves one record of a project by its Key, ignoring case:
// the host's name for core.FindBot.
func botByKeyFold(project core.Project, key string) (core.Bot, bool) {
	return core.FindBot(project, key)
}

func botFlag(botID []string) string {
	if len(botID) == 0 {
		return ""
	}
	return botID[0]
}

func (b *BotReadBackend) BotBoard(projectID string, botID ...string) (model.BotBoardResult, error) {
	projectID, resolvedBotID, err := b.scope(projectID, botFlag(botID))
	if err != nil {
		return model.BotBoardResult{}, err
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
	if b.Projects != nil {
		board = core.BuildBotBoard(b.Projects(), projectID, resolvedBotID, chats, runs)
	}
	result := model.BotBoardResult{
		ProjectID: projectID,
		Groups:    make([]model.BotBoardGroup, 0, len(board.Groups)),
	}
	for _, group := range board.Groups {
		rows := make([]model.BotBoardRow, 0, len(group.Rows))
		for _, row := range group.Rows {
			rows = append(rows, model.BotBoardRow{
				ChatID:         row.ChatID,
				Title:          row.Title,
				Status:         row.Status,
				LastActivityMS: row.LastActivity,
			})
		}
		result.Groups = append(result.Groups, model.BotBoardGroup{
			Key:   group.Key,
			Title: group.Title,
			Rows:  rows,
		})
	}
	return result, nil
}

func (b *BotReadBackend) memoryProjects(homeID, botID string) []string {
	ids := []string{homeID}
	if b.Projects != nil {
		for _, project := range core.BotProjects(b.Projects(), homeID, botID) {
			if project.ID != homeID {
				ids = append(ids, project.ID)
			}
		}
	}
	return ids
}

func botGoals(store *memory.Store, ids []string, botID string) ([]memory.Goal, error) {
	var goals []memory.Goal
	for _, id := range ids {
		rows, err := store.Goals(id, botID)
		if err != nil {
			return nil, err
		}
		goals = append(goals, rows...)
	}
	core.SortBotGoals(goals)
	return goals, nil
}

func (b *BotReadBackend) BotGoals(projectID string, botID ...string) (model.BotGoalsResult, error) {
	projectID, resolvedBotID, err := b.scope(projectID, botFlag(botID))
	if err != nil {
		return model.BotGoalsResult{}, err
	}
	store, err := b.memoryStore()
	if err != nil {
		return model.BotGoalsResult{}, err
	}
	goals, err := botGoals(store, b.memoryProjects(projectID, resolvedBotID), resolvedBotID)
	if err != nil {
		return model.BotGoalsResult{}, err
	}
	return model.BotGoalsResult{ProjectID: projectID, Goals: botGoalDTOs(goals)}, nil
}

func (b *BotReadBackend) BotMemory(projectID string, botID ...string) (model.BotMemoryResult, error) {
	projectID, resolvedBotID, err := b.scope(projectID, botFlag(botID))
	if err != nil {
		return model.BotMemoryResult{}, err
	}
	store, err := b.memoryStore()
	if err != nil {
		return model.BotMemoryResult{}, err
	}
	ids := b.memoryProjects(projectID, resolvedBotID)
	entries, err := store.ListEntries(memory.ScopeBot, projectID, resolvedBotID)
	if err != nil {
		return model.BotMemoryResult{}, err
	}
	for _, id := range ids {
		for _, kind := range []memory.Scope{memory.ScopeProject, memory.ScopeProjectShared} {
			rows, err := store.ListEntries(kind, id, resolvedBotID)
			if err != nil {
				return model.BotMemoryResult{}, err
			}
			entries = append(entries, rows...)
		}
	}
	globalEntries, err := store.ListEntries(memory.ScopeGlobal, "", "")
	if err != nil {
		return model.BotMemoryResult{}, err
	}
	for _, entry := range globalEntries {
		if entry.IsBehavior() {
			entries = append(entries, entry)
		}
	}
	sortBotMemoryEntries(entries)

	goals, err := botGoals(store, ids, resolvedBotID)
	if err != nil {
		return model.BotMemoryResult{}, err
	}

	pending, err := store.Pending(projectID, resolvedBotID)
	if err != nil {
		return model.BotMemoryResult{}, err
	}
	tombstones, err := store.Tombstones()
	if err != nil {
		return model.BotMemoryResult{}, err
	}

	result := model.BotMemoryResult{
		ProjectID:  projectID,
		Entries:    make([]model.BotMemoryEntry, 0, len(entries)),
		Goals:      botGoalDTOs(goals),
		Pending:    make([]model.BotMemoryPending, 0, len(pending)),
		Tombstones: make([]model.BotMemoryTombstone, 0, len(tombstones)),
	}
	for _, entry := range entries {
		result.Entries = append(result.Entries, model.BotMemoryEntry{
			ID: entry.ID, ProjectID: entry.ProjectID, BotID: entry.BotID,
			Source: entry.Source, Confidence: string(entry.Confidence), CreatedMS: botTimeMS(entry.Created), Revision: entry.Updated.UTC().Format(time.RFC3339Nano),
			Scope:     string(entry.Scope),
			Kind:      string(entry.Kind),
			Body:      entry.Body,
			Tags:      append([]string(nil), entry.Tags...),
			Active:    entry.Active(),
			Core:      entry.IsBehavior(),
			Fact:      entry.IsFact(),
			UpdatedMS: botTimeMS(entry.Updated),
		})
	}
	for i, candidate := range pending {
		result.Pending = append(result.Pending, model.BotMemoryPending{
			ID:        botPendingID(i),
			Scope:     string(memory.ScopeProject),
			Kind:      string(candidate.Kind),
			Body:      candidate.Body,
			CreatedMS: botTimeMS(candidate.Created),
		})
	}
	for _, tombstone := range tombstones {
		if !slices.ContainsFunc(ids, func(id string) bool { return core.BotTombstoneBelongsTo(tombstone, id, resolvedBotID) }) {
			continue
		}
		result.Tombstones = append(result.Tombstones, model.BotMemoryTombstone{
			ID: tombstone.ID, ProjectID: tombstone.ProjectID, BotID: tombstone.BotID, Scope: string(tombstone.Scope),
			Body:      botTombstoneBody(tombstone),
			DeletedMS: botTimeMS(tombstone.DeletedAt),
		})
	}
	return result, nil
}

func (b *BotReadBackend) memoryStore() (*memory.Store, error) {
	if b.Memory == nil {
		return nil, errors.New("hostcore: bot memory is not configured")
	}
	return b.Memory()
}

func botGoalDTOs(goals []memory.Goal) []model.BotGoal {
	out := make([]model.BotGoal, 0, len(goals))
	for _, goal := range goals {
		dto := model.BotGoal{
			ID: goal.ID, ProjectID: goal.ProjectID,
			Title:    goal.Title,
			Status:   string(goal.Status),
			Plan:     make([]model.BotGoalStep, 0, len(goal.Plan)),
			Progress: make([]model.BotGoalProgress, 0, len(goal.Progress)),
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
			dto.Plan = append(dto.Plan, model.BotGoalStep{Text: step.Text, Done: step.Done})
		}
		for _, progress := range goal.Progress {
			entry := model.BotGoalProgress{Conclusion: progress.Conclusion}
			entry.AtMS = botTimeMS(progress.At)
			dto.Progress = append(dto.Progress, entry)
		}
		out = append(out, dto)
	}
	return out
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
