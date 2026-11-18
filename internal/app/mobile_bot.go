package app

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"jijm/internal/memory"
	"jijm/internal/remote"
)

// The paired client's read-only projection of one project's bot: its
// deterministic board, its goals and its curated memory. Everything here is a
// pure read, so a phone can refresh freely; nothing writes memory, goals or
// chat state and no model is called.
//
// The three methods are remote.BotBackend, which the mobile server calls on the
// UI thread through callUI. A project this process does not know, or one with
// no bot chat, answers remote.ErrUnknownProject; the server has already refused
// an empty project id as bad_request.

// BotBoard implements remote.BotBackend. It derives the board from the same
// chat and run facts the desktop board reads, so the phone and the desktop
// never disagree about a chat's group or its one-line status.
func (a *App) BotBoard(projectID string) (remote.BotBoardResult, error) {
	projectID, err := a.botProjectScope(projectID)
	if err != nil {
		return remote.BotBoardResult{}, err
	}
	board := a.botProjectBoard(projectID)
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

// BotGoals implements remote.BotBackend. It reads goals.md through the memory
// store, sorted exactly as the desktop Goals view sorts them.
func (a *App) BotGoals(projectID string) (remote.BotGoalsResult, error) {
	projectID, err := a.botProjectScope(projectID)
	if err != nil {
		return remote.BotGoalsResult{}, err
	}
	store, err := a.botMemoryStore()
	if err != nil {
		return remote.BotGoalsResult{}, err
	}
	goals, err := store.Goals(projectID)
	if err != nil {
		return remote.BotGoalsResult{}, err
	}
	sortBotGoals(goals)
	return remote.BotGoalsResult{ProjectID: projectID, Goals: botGoalDTOs(goals)}, nil
}

// BotMemory implements remote.BotBackend. It returns the same data the
// desktop's bot memory surfaces read: the project's entries (current and
// superseded), the global behavior entries that are injected into the memory
// core, the project's goals, its pending candidates and the deletion records
// that belong to this project or to the global scope.
func (a *App) BotMemory(projectID string) (remote.BotMemoryResult, error) {
	projectID, err := a.botProjectScope(projectID)
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	store, err := a.botMemoryStore()
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	// ListEntries is deliberate: the phone's 全部 view shows superseded and
	// expired versions too, each with Active=false, so "since when is this no
	// longer true" has an answer. Current would hide exactly those rows.
	projectEntries, err := store.ListEntries(memory.ScopeProject, projectID)
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	globalEntries, err := store.ListEntries(memory.ScopeGlobal, "")
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	entries := make([]memory.Entry, 0, len(projectEntries)+len(globalEntries))
	entries = append(entries, projectEntries...)
	for _, entry := range globalEntries {
		// Only the global behavior memory is shown next to a project: it is
		// the part the core injects. Global facts and decisions stay in their
		// own scope and are reached through search instead.
		if entry.IsBehavior() {
			entries = append(entries, entry)
		}
	}
	sortBotMemoryEntries(entries)

	goals, err := store.Goals(projectID)
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	sortBotGoals(goals)

	pending, err := store.Pending(projectID)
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
			Tags:      append([]string(nil), entry.Tags...),
			Active:    entry.Active(),
			Core:      entry.IsBehavior(),
			Fact:      entry.IsFact(),
			UpdatedMS: botTimeMS(entry.Updated),
		})
	}
	for i, candidate := range pending {
		// A pending candidate has no stored id; its position in the
		// project's append-only file is its identity for the read-only view.
		result.Pending = append(result.Pending, remote.BotMemoryPending{
			ID:        botPendingID(i),
			Scope:     string(memory.ScopeProject),
			Kind:      string(candidate.Kind),
			Body:      candidate.Body,
			CreatedMS: botTimeMS(candidate.Created),
		})
	}
	for _, tombstone := range tombstones {
		if !botTombstoneBelongsTo(tombstone, projectID) {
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

// RenameBot implements remote.BotRenamer: it renames the bot behind one bot
// chat. Project.Bot.Name is the authoritative name and the desktop Bots row
// reads it; the bot chat's meta.Title is the copy that was made when the chat
// was created and is what the phone shows, so both move together. The name is
// validated before anything is written and the record is written first, so a
// chat save that cannot run is rolled back instead of leaving the two
// disagreeing.
func (a *App) RenameBot(chatID, name string) (remote.BotRenameResult, error) {
	chatID = strings.TrimSpace(chatID)
	c := a.chatByID(chatID)
	if c == nil {
		return remote.BotRenameResult{}, remote.ErrUnknownChat
	}
	if ChatRoleOf(c.meta) != ChatRoleBot {
		return remote.BotRenameResult{}, fmt.Errorf("%w: chat %q is not a bot chat",
			remote.ErrBotInvalid, chatID)
	}
	// cleanName collapses whitespace, and a name is refused rather than cut:
	// a silently truncated name is a different name than the person typed.
	name = cleanName(name)
	if name == "" {
		return remote.BotRenameResult{}, fmt.Errorf("%w: bot name is empty", remote.ErrBotInvalid)
	}
	if runes := len([]rune(name)); runes > botNameMaxRunes {
		return remote.BotRenameResult{}, fmt.Errorf("%w: bot name is %d characters; limit is %d",
			remote.ErrBotInvalid, runes, botNameMaxRunes)
	}

	projectID := strings.TrimSpace(c.meta.ProjectID)
	project, ok := a.projectByID(projectID)
	if !ok {
		return remote.BotRenameResult{}, remote.ErrUnknownProject
	}
	previous, ok := project.ProjectBot()
	if !ok {
		// Rare: the bot chat exists, so its project normally has a record.
		previous = a.ensureProjectBotRecord(project, projectID)
	}
	store := a.docStore()
	if store == nil {
		return remote.BotRenameResult{}, fmt.Errorf("%w: the workspace document is not open", remote.ErrNotReady)
	}

	next := previous.Clone()
	next.Name = name
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	updated, err := UpdateBot(ctx, store, next)
	cancel()
	if err != nil {
		return remote.BotRenameResult{}, err
	}
	// Adopt before the chat save so the loaded project row and the desktop
	// Bots row show the new name immediately, not after a reload.
	a.adoptProjectBot(projectID, updated)
	if !a.renameChat(chatID, updated.Name) {
		// The record is written but the chat title could not be, so put the
		// record back: the two names must never disagree. The restore is
		// best effort — the chats list not being loaded is the one realistic
		// cause, and it is the case where a retry will succeed later.
		restore := updated.Clone()
		restore.Name = previous.Name
		restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
		restored, restoreErr := UpdateBot(restoreCtx, store, restore)
		restoreCancel()
		if restoreErr == nil {
			a.adoptProjectBot(projectID, restored)
		}
		return remote.BotRenameResult{}, fmt.Errorf("%w: the bot chat could not be renamed", remote.ErrNotReady)
	}
	return remote.BotRenameResult{ChatID: chatID, Name: updated.Name}, nil
}

// botProjectScope trims the id and refuses a project this process does not
// know or one that has no bot chat. Both read as unknown_project: the phone's
// answer is the same whether the project is missing or simply has no bot yet.
func (a *App) botProjectScope(projectID string) (string, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return "", remote.ErrUnknownProject
	}
	if _, ok := a.projectByID(projectID); !ok {
		return "", remote.ErrUnknownProject
	}
	if a.botChatForProject(projectID) == nil {
		return "", remote.ErrUnknownProject
	}
	return projectID, nil
}

// botMemoryStore opens the memory store the bot reads. Opening is idempotent
// and never overwrites user files; it is the same store every bot tool uses.
func (a *App) botMemoryStore() (*memory.Store, error) {
	root, err := BotMemoryRoot()
	if err != nil {
		return nil, err
	}
	return memory.Open(root)
}

// botGoalDTOs maps goals to the wire shape. Plan, progress and links are always
// arrays, so a client never decodes null into a non-optional list.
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

// sortBotMemoryEntries orders entries newest update first, id ascending as the
// deterministic tie-break. The wire order is stable across refreshes, so a
// phone's list does not reshuffle when nothing changed.
func sortBotMemoryEntries(entries []memory.Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		if !left.Updated.Equal(right.Updated) {
			return left.Updated.After(right.Updated)
		}
		return left.ID < right.ID
	})
}

// botPendingID names one pending candidate by its position in the project's
// append-only file. Candidates carry no stored id, and an id is what the phone
// needs for a stable list identity.
func botPendingID(index int) string {
	return "pending-" + strconv.Itoa(index+1)
}

// botTimeMS renders an optional time as unix milliseconds, with the zero time
// reading as 0 rather than a huge negative number.
func botTimeMS(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}

// botTombstoneBody is the one line the 已删除 list shows. The deletion reason
// is the useful text when there is one; a deletion recorded without a reason
// still says what kind of record went away instead of leaving a blank row.
func botTombstoneBody(tombstone memory.Tombstone) string {
	if reason := strings.TrimSpace(tombstone.Reason); reason != "" {
		return reason
	}
	if kind := strings.TrimSpace(string(tombstone.Kind)); kind != "" {
		return kind + "（已删除）"
	}
	return "已删除"
}

// botTombstoneBelongsTo reports whether a deletion record is part of this
// project's memory view: its own project's records and the global ones.
func botTombstoneBelongsTo(tombstone memory.Tombstone, projectID string) bool {
	switch tombstone.Scope {
	case memory.ScopeProject:
		return strings.TrimSpace(tombstone.ProjectID) == projectID
	case memory.ScopeGlobal:
		return true
	}
	// A record written before the scope field still names its project.
	return strings.TrimSpace(tombstone.ProjectID) == projectID
}
