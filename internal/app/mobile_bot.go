package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
// UI thread through callUI. They take the project and the bot it belongs to;
// the bot id is variadic so the pre-multi-bot wire (which only sends a project
// id) still asks for the primary bot without changing bot.board/goals/memory
// until P2 passes bot_id. A project this process does not know, or a bot
// record it does not hold, answers remote.ErrUnknownProject; the server has
// already refused an empty project id as bad_request.

// BotBoard implements remote.BotBackend. It derives the board from the same
// chat and run facts the desktop board reads, so the phone and the desktop
// never disagree about a chat's group or its one-line status.
func (a *App) BotBoard(projectID string, botID ...string) (remote.BotBoardResult, error) {
	projectID, resolvedBotID, err := a.botProjectScope(projectID, botFlag(botID))
	if err != nil {
		return remote.BotBoardResult{}, err
	}
	board := a.botProjectBoard(projectID, resolvedBotID)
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
func (a *App) BotGoals(projectID string, botID ...string) (remote.BotGoalsResult, error) {
	projectID, resolvedBotID, err := a.botProjectScope(projectID, botFlag(botID))
	if err != nil {
		return remote.BotGoalsResult{}, err
	}
	store, err := a.botMemoryStore()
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

// BotMemory implements remote.BotBackend. It returns the same data the
// desktop's bot memory surfaces read: the project's entries (current and
// superseded), the global behavior entries that are injected into the memory
// core, the project's goals, its pending candidates and the deletion records
// that belong to this project or to the global scope.
func (a *App) BotMemory(projectID string, botID ...string) (remote.BotMemoryResult, error) {
	projectID, resolvedBotID, err := a.botProjectScope(projectID, botFlag(botID))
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
	projectEntries, err := store.ListEntries(memory.ScopeProject, projectID, resolvedBotID)
	if err != nil {
		return remote.BotMemoryResult{}, err
	}
	globalEntries, err := store.ListEntries(memory.ScopeGlobal, "", "")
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

// --- bot lifecycle ---------------------------------------------------------
//
// CreateBot, UpdateBot, RenameBotByID and DeleteBot are the internal entry
// points the bot management UI (and, in P2, the remote protocol) uses. Each
// one keeps the project row and the bot's chat in step: a failed second write
// rolls the first back, so there is no half-created or half-deleted bot.

// BotPatch is one bot update. A nil field is left alone, so a caller only
// names what it changes.
type BotPatch struct {
	Name           *string
	Instructions   *string
	Model          *string
	Effort         *string
	MemoryScope    *string
	ProactiveLevel *string
	Skills         *[]string
}

// ErrBotPrimaryUndeletable means the caller tried to delete the project's
// primary bot: its key is the project id, and the old chats and work chats all
// point at it.
var ErrBotPrimaryUndeletable = errors.New("app: the primary bot cannot be deleted")

// newBotIDFunc generates a new bot id. It is a variable so a test can force a
// collision; production always uses newChatID (8 lowercase hex).
var newBotIDFunc = newChatID

// createBotChat ensures a new bot's chat. It is a variable so a test can make
// the chat half fail and check that CreateBot rolls the record back.
var createBotChat = func(a *App, projectID, botID string) (Chat, bool, error) {
	return a.EnsureBotChat(projectID, botID)
}

// isBotIDShape reports whether id has the new-bot shape: 8 lowercase hex.
func isBotIDShape(id string) bool {
	if len(id) != 8 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// newBotRecordID picks a new bot id: 8 lowercase hex, unique in the project's
// list, different from the project id, and not already used by a runtime or
// memory directory a deleted bot may have left behind.
func newBotRecordID(projectID string, bots []Bot) (string, error) {
	used := make(map[string]bool, len(bots))
	for _, bot := range bots {
		used[normalizeChatRef(bot.Key())] = true
	}
	for attempt := 0; attempt < 100; attempt++ {
		id := normalizeChatRef(newBotIDFunc())
		if !isBotIDShape(id) || id == normalizeChatRef(projectID) || used[id] {
			continue
		}
		if err := validateBotID(id); err != nil {
			continue
		}
		root, err := BotRuntimeRootFor(projectID, id)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(root); err == nil {
			// Reusing a deleted bot's directory would read its audit files
			// as this bot's state.
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		memoryRoot, err := BotMemoryRoot()
		if err != nil {
			return "", err
		}
		memoryDir := filepath.Join(memoryRoot, "projects", projectID, "bots", id)
		if _, err := os.Stat(memoryDir); err == nil {
			// Reusing a deleted bot's memory tree would read its goals,
			// entries and pending candidates as this bot's state.
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return id, nil
	}
	return "", errors.New("app: could not generate a unique bot id")
}

// defaultBotNameForCount is the default name of the next bot: the current
// count plus one, never below two (the primary is "Bot").
func defaultBotNameForCount(count int) string {
	return fmt.Sprintf("%s %d", BotDefaultName, max(count+1, 2))
}

// applyBotPatch returns the record with the patch applied. The identity fields
// are the caller's responsibility: an update never moves a bot's Key.
func applyBotPatch(record Bot, patch BotPatch) Bot {
	out := record.Clone()
	if patch.Name != nil {
		out.Name = cleanName(*patch.Name)
	}
	if patch.Instructions != nil {
		out.Instructions = strings.TrimSpace(*patch.Instructions)
	}
	if patch.Model != nil {
		out.Model = strings.TrimSpace(*patch.Model)
	}
	if patch.Effort != nil {
		out.Effort = strings.ToLower(strings.TrimSpace(*patch.Effort))
	}
	if patch.MemoryScope != nil {
		out.MemoryScope = strings.TrimSpace(*patch.MemoryScope)
	}
	if patch.ProactiveLevel != nil {
		out.ProactiveLevel = strings.TrimSpace(*patch.ProactiveLevel)
	}
	if patch.Skills != nil {
		out.Skills = append([]string(nil), (*patch.Skills)...)
	}
	return out
}

// writeProjectBots writes a project's whole bot list. It loads the current
// row, writes the list through the ordinary project save (so a concurrent
// create on another instance merges rather than being overwritten), and
// returns the list the document actually holds. The legacy Bot alias is
// cleared by the write.
func (a *App) writeProjectBots(ctx context.Context, projectID string, bots []Bot) ([]Bot, error) {
	projectID = strings.TrimSpace(projectID)
	normalized, _ := normalizeProjectBots(projectID, cloneBotList(bots), nil)
	if err := ValidateBotList(projectID, normalized); err != nil {
		return nil, err
	}
	store := a.docStore()
	if store == nil {
		return nil, fmt.Errorf("%w: the workspace document is not open", remote.ErrNotReady)
	}
	projects, version, err := LoadProjects(ctx, store)
	if err != nil {
		return nil, err
	}
	local := cloneProjects(projects)
	found := false
	for i := range local {
		if local[i].ID != projectID {
			continue
		}
		local[i].Bots = cloneBotList(normalized)
		local[i].Bot = nil
		found = true
	}
	if !found {
		return nil, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	result, err := SaveProjects(ctx, store, local, version, projects)
	if err != nil {
		return nil, err
	}
	written := normalized
	for _, project := range result.Items {
		if project.ID == projectID {
			written = ProjectBots(project)
		}
	}
	return written, nil
}

// validateBotName applies the rename rule: whitespace collapsed, non-empty,
// at most botNameMaxRunes runes.
func validateBotName(name string) (string, error) {
	name = cleanName(name)
	if name == "" {
		return "", fmt.Errorf("%w: bot name is empty", remote.ErrBotInvalid)
	}
	if runes := len([]rune(name)); runes > botNameMaxRunes {
		return "", fmt.Errorf("%w: bot name is %d characters; limit is %d",
			remote.ErrBotInvalid, runes, botNameMaxRunes)
	}
	return name, nil
}

// CreateBot creates one bot in a project and its bot chat. The name defaults
// to Bot N (N = current count + 1, at least 2); duplicate names are allowed,
// because a name is not an identity. The record is written first and the chat
// second: a chat that cannot be created rolls the saved list back.
func (a *App) CreateBot(projectID, name string) (Bot, Chat, error) {
	projectID = strings.TrimSpace(projectID)
	if err := validateBotProjectID(projectID); err != nil {
		return Bot{}, Chat{}, err
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return Bot{}, Chat{}, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	bots := ProjectBots(project)
	if len(bots) >= projectBotsMax {
		return Bot{}, Chat{}, fmt.Errorf("app: project %q already has %d bots; the limit is %d",
			projectID, len(bots), projectBotsMax)
	}
	name = cleanName(name)
	if name == "" {
		name = defaultBotNameForCount(len(bots))
	}
	if _, err := validateBotName(name); err != nil {
		return Bot{}, Chat{}, err
	}
	id, err := newBotRecordID(projectID, bots)
	if err != nil {
		return Bot{}, Chat{}, err
	}
	record := Bot{ID: id, ProjectID: projectID, Name: name,
		MemoryScope: BotMemoryScopeProject, ProactiveLevel: BotProactiveQuiet,
		Created: time.Now().Unix()}
	if err := record.Validate(); err != nil {
		return Bot{}, Chat{}, err
	}
	next := append(cloneBotList(bots), record.Clone())
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	written, err := a.writeProjectBots(ctx, projectID, next)
	cancel()
	if err != nil {
		return Bot{}, Chat{}, err
	}
	a.adoptProjectBots(projectID, written)
	stored := record
	for _, candidate := range written {
		if normalizeChatRef(candidate.Key()) == normalizeChatRef(id) {
			stored = candidate
		}
	}
	chat, _, err := createBotChat(a, projectID, stored.Key())
	if err != nil {
		// The list is on disk but the chat is not; put the list back so a
		// failed create leaves no record without its conversation.
		restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
		if restored, restoreErr := a.writeProjectBots(restoreCtx, projectID, bots); restoreErr == nil {
			a.adoptProjectBots(projectID, restored)
		}
		restoreCancel()
		return Bot{}, Chat{}, err
	}
	return stored, chat, nil
}

// UpdateBot applies a patch to one bot. The identity and creation time are the
// stored ones, and a record that does not validate is refused before anything
// is written. It does not touch the bot chat's title: RenameBotByID is the
// path that keeps both names in step.
func (a *App) UpdateBot(projectID, botID string, patch BotPatch) (Bot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return Bot{}, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	previous, ok := botByKeyFold(project, botID)
	if !ok {
		return Bot{}, fmt.Errorf("%w: %q", ErrProjectBotMissing, botID)
	}
	next := applyBotPatch(previous, patch)
	next.ID = previous.Key()
	next.ProjectID = projectID
	if err := next.Validate(); err != nil {
		return Bot{}, err
	}
	store := a.docStore()
	if store == nil {
		return Bot{}, fmt.Errorf("%w: the workspace document is not open", remote.ErrNotReady)
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	updated, err := UpdateBot(ctx, store, next)
	cancel()
	if err != nil {
		return Bot{}, err
	}
	a.adoptProjectBot(projectID, updated)
	return updated, nil
}

// RenameBotByID renames one bot by its id. The record is written first and the
// bot chat title second; a title that cannot be written puts the old name back
// so the two never disagree. It is the entry point the desktop uses.
func (a *App) RenameBotByID(projectID, botID, name string) (remote.BotRenameResult, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	name, err := validateBotName(name)
	if err != nil {
		return remote.BotRenameResult{}, err
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return remote.BotRenameResult{}, remote.ErrUnknownProject
	}
	previous, ok := botByKeyFold(project, botID)
	if !ok {
		return remote.BotRenameResult{}, fmt.Errorf("%w: bot %q is not in project %q",
			remote.ErrBotInvalid, botID, projectID)
	}
	store := a.docStore()
	if store == nil {
		return remote.BotRenameResult{}, fmt.Errorf("%w: the workspace document is not open", remote.ErrNotReady)
	}
	next := previous.Clone()
	next.ID = previous.Key()
	next.ProjectID = projectID
	next.Name = name
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	updated, err := UpdateBot(ctx, store, next)
	cancel()
	if err != nil {
		return remote.BotRenameResult{}, err
	}
	a.adoptProjectBot(projectID, updated)
	rollback := func() {
		restore := updated.Clone()
		restore.Name = previous.Name
		restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
		if restored, restoreErr := UpdateBot(restoreCtx, store, restore); restoreErr == nil {
			a.adoptProjectBot(projectID, restored)
		}
		restoreCancel()
	}
	key := updated.Key()
	var chatID string
	if chat := a.botChatForBot(projectID, key); chat != nil {
		chatID = chat.meta.ID
		if !a.renameChat(chatID, updated.Name) {
			rollback()
			return remote.BotRenameResult{}, fmt.Errorf("%w: the bot chat could not be renamed", remote.ErrNotReady)
		}
	} else {
		chat, _, err := a.EnsureBotChat(projectID, key)
		if err != nil {
			rollback()
			return remote.BotRenameResult{}, err
		}
		chatID = chat.ID
	}
	return remote.BotRenameResult{ChatID: chatID, Name: updated.Name}, nil
}

// RenameBot implements remote.BotRenamer: it renames the bot behind one bot
// chat. It is the compatibility wrapper for a client that only knows the chat
// id: the chat's BotID names the record, and a chat with none falls back to
// the primary. The name is validated before anything is written.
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
	// Validate before the record lookup: an invalid name must not create a
	// missing primary record as a side effect.
	if _, err := validateBotName(name); err != nil {
		return remote.BotRenameResult{}, err
	}
	projectID := strings.TrimSpace(c.meta.ProjectID)
	project, ok := a.projectByID(projectID)
	if !ok {
		return remote.BotRenameResult{}, remote.ErrUnknownProject
	}
	botID := normalizeChatRef(c.meta.BotID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	if _, ok := botByKeyFold(project, botID); !ok {
		if botID != normalizeChatRef(projectID) {
			return remote.BotRenameResult{}, fmt.Errorf("%w: bot %q is not in project %q",
				remote.ErrBotInvalid, botID, projectID)
		}
		// Rare: the bot chat exists, so its project normally has a record.
		a.ensureProjectBotRecord(project, projectID)
	}
	return a.RenameBotByID(projectID, botID, name)
}

// DeleteBot removes one bot from its project. It is not a hard delete: the
// bot's own chat and every work chat it created are archived through the
// explicit delete path, then the record is removed. The bot's goals, memory
// and runtime files stay on disk, unread by any UI, and the other bots and the
// person's chats are untouched.
//
// The order is deliberate: stop triggering, archive (and persist), remove the
// record. A failed archive leaves the record; a failed record write restores
// the archive flags. The primary bot cannot be deleted, because the old chats
// and work chats all point at its key.
func (a *App) DeleteBot(projectID, botID string) ([]string, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	if err := validateBotProjectID(projectID); err != nil {
		return nil, err
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	bots := ProjectBots(project)
	index := -1
	for i := range bots {
		if normalizeChatRef(bots[i].Key()) == botID {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, fmt.Errorf("%w: %q", ErrProjectBotMissing, botID)
	}
	if botID == normalizeChatRef(projectID) {
		return nil, fmt.Errorf("%w: %q", ErrBotPrimaryUndeletable, botID)
	}

	// No later event may open this bot again or start another run. A run
	// already in flight is allowed to finish and write its reply.
	a.bots.drop(botID)

	changed := a.archiveChatsForBot(projectID, botID, time.Now())
	ids := make([]string, 0, len(changed))
	for _, c := range changed {
		ids = append(ids, c.meta.ID)
	}
	if len(changed) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		err := a.persistChatsNow(ctx)
		cancel()
		if err != nil {
			restoreChatArchives(changed)
			return nil, err
		}
	}

	remaining := make([]Bot, 0, len(bots)-1)
	for i, bot := range bots {
		if i == index {
			continue
		}
		remaining = append(remaining, bot.Clone())
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	written, err := a.writeProjectBots(ctx, projectID, remaining)
	cancel()
	if err != nil {
		restoreChatArchives(changed)
		if len(changed) > 0 {
			restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
			_ = a.persistChatsNow(restoreCtx)
			restoreCancel()
		}
		return nil, err
	}
	// The save merges rather than replaces: a concurrent remote edit can keep
	// this bot (the remote copy wins). Adopting that list would report a
	// delete that did not happen while its chats stay archived, so restore
	// them and fail instead.
	for _, bot := range written {
		if normalizeChatRef(bot.Key()) != botID {
			continue
		}
		restoreChatArchives(changed)
		if len(changed) > 0 {
			restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
			restoreErr := a.persistChatsNow(restoreCtx)
			restoreCancel()
			if restoreErr != nil {
				return nil, fmt.Errorf("app: bot %q was kept by a concurrent edit and its chats could not be restored: %w", botID, restoreErr)
			}
		}
		return nil, fmt.Errorf("app: bot %q was kept by a concurrent edit; the delete did not apply", botID)
	}
	a.adoptProjectBots(projectID, written)
	return ids, nil
}

// botFlag is the variadic bot id a BotBackend method received. Calling
// BotBoard(projectID) keeps asking for the primary bot, which is what the
// pre-multi-bot protocol means.
func botFlag(botID []string) string {
	if len(botID) == 0 {
		return ""
	}
	return botID[0]
}

// botProjectScope trims the ids and refuses a project this process does not
// know or a bot record it does not hold. Both read as unknown_project: the
// phone's answer is the same whether the project is missing, the bot was
// deleted, or the project simply has no bot yet.
func (a *App) botProjectScope(projectID, botID string) (string, string, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return "", "", remote.ErrUnknownProject
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return "", "", remote.ErrUnknownProject
	}
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	if _, ok := botByKeyFold(project, botID); !ok {
		return "", "", remote.ErrUnknownProject
	}
	return projectID, botID, nil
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

// botTombstoneBelongsTo reports whether a deletion record is part of one
// bot's memory view: the records of (project, bot) and the global ones. A
// tombstone with no bot id was written before per-bot memory, so it belongs to
// the primary bot and a new bot never sees it.
func botTombstoneBelongsTo(tombstone memory.Tombstone, projectID, botID string) bool {
	projectID = strings.TrimSpace(projectID)
	switch tombstone.Scope {
	case memory.ScopeProject:
		return strings.TrimSpace(tombstone.ProjectID) == projectID &&
			normalizeBotScope(projectID, tombstone.BotID) == normalizeBotScope(projectID, botID)
	case memory.ScopeGlobal:
		return true
	}
	// A record written before the scope field still names its project.
	return strings.TrimSpace(tombstone.ProjectID) == projectID &&
		normalizeBotScope(projectID, tombstone.BotID) == normalizeBotScope(projectID, botID)
}

// normalizeBotScope collapses the primary bot to one representation: an empty
// id, or the project's own id, means the primary and keeps the legacy paths.
func normalizeBotScope(projectID, botID string) string {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" || botID == normalizeChatRef(projectID) {
		return ""
	}
	return botID
}
