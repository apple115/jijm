package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

type BotPatch struct {
	Name           *string
	Instructions   *string
	Model          *string
	Effort         *string
	MemoryScope    *string
	ProactiveLevel *string
	Skills         *[]string
}

var ErrBotPrimaryUndeletable = errors.New("app: the primary bot cannot be deleted")

var newBotIDFunc = newChatID

var createBotChat = func(a *App, projectID, botID string) (Chat, bool, error) {
	return a.EnsureBotChat(projectID, botID)
}

func isBotIDShape(id string) bool { return validChatID(id) }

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

			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return id, nil
	}
	return "", errors.New("app: could not generate a unique bot id")
}

func defaultBotNameForCount(count int) string {
	return fmt.Sprintf("%s %d", BotDefaultName, max(count+1, 2))
}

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

func (a *App) CreateBot(projectID, name string) (Bot, Chat, error) {
	return a.CreateBotWithOptions(projectID, name, "", "")
}

func (a *App) CreateBotWithOptions(projectID, name, instructions, model string) (Bot, Chat, error) {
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
	record := Bot{
		ID:             id,
		ProjectID:      projectID,
		Name:           name,
		Instructions:   strings.TrimSpace(instructions),
		Model:          strings.TrimSpace(model),
		MemoryScope:    BotMemoryScopeProject,
		ProactiveLevel: BotProactiveQuiet,
		Created:        time.Now().Unix(),
	}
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

		restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
		if restored, restoreErr := a.writeProjectBots(restoreCtx, projectID, bots); restoreErr == nil {
			a.adoptProjectBots(projectID, restored)
		}
		restoreCancel()
		return Bot{}, Chat{}, err
	}
	return stored, chat, nil
}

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
	previous, ok := core.FindBot(project, botID)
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
	previous, ok := core.FindBot(project, botID)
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

func (a *App) botMemoryStore() (*memory.Store, error) {
	root, err := BotMemoryRoot()
	if err != nil {
		return nil, err
	}
	return memory.Open(root)
}
