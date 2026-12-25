package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

func (a *App) workProjects() []Project { return core.WorkProjects(a.projects) }

func (a *App) createStandaloneBot(name, instructions, model string) (Bot, Chat, error) {
	home, err := core.NewBotHome(cleanName(name), instructions, model, time.Now())
	if err != nil {
		return Bot{}, Chat{}, err
	}
	written, err := a.writeProjectOp(func(ctx context.Context, store DocStore) error {
		projects, err := LoadProjects(ctx, store)
		if err != nil {
			return err
		}
		for _, project := range projects {
			if project.ID == home.ID {
				return fmt.Errorf("app: project id %q is already used", home.ID)
			}
		}
		return store.UpsertProject(home)
	})
	if err != nil {
		return Bot{}, Chat{}, err
	}
	stored, ok := projectInList(written, home.ID)
	if !ok {
		return Bot{}, Chat{}, fmt.Errorf("%w: %q", ErrBotProjectMissing, home.ID)
	}
	bot, ok := botByKey(stored, stored.ID)
	if !ok {
		return Bot{}, Chat{}, fmt.Errorf("%w: %q", ErrProjectBotMissing, stored.ID)
	}
	chat, _, err := a.EnsureBotChat(stored.ID, bot.Key())
	if err != nil {
		a.removeProjectRow(stored.ID)
		return Bot{}, Chat{}, err
	}
	return bot, chat, nil
}

func (a *App) deleteStandaloneBotLocal(homeID, botID string) (remote.BotDeleteResult, error) {
	homeID = strings.TrimSpace(homeID)
	botID = normalizeChatRef(botID)
	home, ok := a.projectByID(homeID)
	if !ok || !home.BotHome {
		return remote.BotDeleteResult{}, fmt.Errorf("%w: %q", ErrBotProjectMissing, homeID)
	}
	if botID == "" {
		if bots := ProjectBots(home); len(bots) == 1 {
			botID = normalizeChatRef(bots[0].Key())
		} else {
			botID = normalizeChatRef(homeID)
		}
	}
	bot, ok := botByKey(home, botID)
	if !ok {
		return remote.BotDeleteResult{}, fmt.Errorf("%w: %q", ErrProjectBotMissing, botID)
	}
	key := normalizeChatRef(bot.Key())

	botChatIDs := make(map[string]bool)
	var toArchive []*chatState
	for _, c := range a.chats {
		if c == nil || chatArchived(c) || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) != homeID {
			continue
		}
		cBot := normalizeChatRef(c.meta.BotID)
		if cBot == key || cBot == "" {
			botChatIDs[strings.TrimSpace(c.meta.ID)] = true
			toArchive = append(toArchive, c)
		}
	}
	for _, c := range a.chats {
		if c == nil || chatArchived(c) || ChatRoleOf(c.meta) != ChatRoleWork {
			continue
		}
		if botChatIDs[strings.TrimSpace(c.meta.ParentChat)] ||
			(strings.TrimSpace(c.meta.ProjectID) == homeID && normalizeChatRef(c.meta.BotID) == key) {
			toArchive = append(toArchive, c)
		}
	}

	now := time.Now()
	nowMS := now.UnixMilli()
	archivedIDs := make([]string, 0, len(toArchive))
	for _, c := range toArchive {
		c.meta.ArchivedAt = nowMS
		archivedIDs = append(archivedIDs, c.meta.ID)
	}
	if len(toArchive) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		err := a.persistChatsNow(ctx, toArchive)
		cancel()
		if err != nil {
			restoreChatArchives(toArchive)
			return remote.BotDeleteResult{}, err
		}
	}

	var unassigned []string
	_, err := a.writeProjectOp(func(ctx context.Context, store DocStore) error {
		projects, err := LoadProjects(ctx, store)
		if err != nil {
			return err
		}
		for _, project := range projects {
			if strings.TrimSpace(project.ID) == homeID {
				continue
			}
			if !project.BotHome && strings.TrimSpace(project.OwnerHomeID) == homeID &&
				normalizeChatRef(project.OwnerBotID) == key {
				project.OwnerHomeID, project.OwnerBotID = "", ""
				if err := store.UpsertProject(project); err != nil {
					return err
				}
				unassigned = append(unassigned, project.ID)
			}
		}
		return store.RemoveProject(homeID)
	})
	if err != nil {
		restoreChatArchives(toArchive)
		if len(toArchive) > 0 {
			restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
			_ = a.persistChatsNow(restoreCtx, toArchive)
			restoreCancel()
		}
		return remote.BotDeleteResult{}, err
	}
	result := remote.BotDeleteResult{
		HomeID:          homeID,
		BotID:           key,
		ArchivedChatIDs: archivedIDs,
		UnassignedIDs:   unassigned,
	}
	a.applyBotDeleted(result)
	return result, nil
}

func (a *App) removeProjectRow(projectID string) {
	_, _ = a.writeProjectOp(func(_ context.Context, store DocStore) error {
		return store.RemoveProject(projectID)
	})
}

func (a *App) assignBotOwner(projectID, homeID, botID string) error {
	projectID = strings.TrimSpace(projectID)
	homeID = strings.TrimSpace(homeID)
	botID = normalizeChatRef(botID)
	_, err := a.writeProjectOp(func(ctx context.Context, store DocStore) error {
		projects, err := LoadProjects(ctx, store)
		if err != nil {
			return err
		}
		target, home := -1, -1
		for i := range projects {
			switch projects[i].ID {
			case projectID:
				target = i
			case homeID:
				home = i
			}
		}
		if target < 0 {
			return fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
		}
		var homeProject *Project
		if homeID != "" {
			if home < 0 {
				return fmt.Errorf("%w: %q", ErrBotProjectMissing, homeID)
			}
			homeProject = &projects[home]
		}
		if err := core.SetProjectOwner(&projects[target], homeProject, botID); err != nil {
			return err
		}
		return store.UpsertProject(projects[target])
	})
	return err
}

func (a *App) writeProjectOp(change func(context.Context, DocStore) error) ([]Project, error) {
	if a.projectSaving {
		return nil, fmt.Errorf("app: a project save is already running")
	}
	store := a.docStore()
	if store == nil {
		return nil, fmt.Errorf("%w: the workspace document is not open", remote.ErrNotReady)
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	if err := change(ctx, store); err != nil {
		return nil, err
	}
	loaded, err := LoadProjects(ctx, store)
	if err != nil {
		return nil, err
	}
	a.applyProjects(loaded)
	a.projectsLoaded = true
	return loaded, nil
}

func projectInList(projects []Project, id string) (Project, bool) {
	id = strings.TrimSpace(id)
	for _, project := range projects {
		if strings.TrimSpace(project.ID) == id {
			return project, true
		}
	}
	return Project{}, false
}

func (a *App) projectOwnerName(project Project) string {
	homeID, botID := core.ProjectOwner(project)
	if homeID == "" || botID == "" {
		return ""
	}
	if home, ok := a.projectByID(homeID); ok {
		if bot, ok := botByKey(home, botID); ok {
			return botEntryName(bot, nil)
		}
	}
	if normalizeChatRef(homeID) == normalizeChatRef(botID) {
		return BotDefaultName
	}
	return botID
}

func (a *App) managedBot(homeID, botID string) (Project, Bot, bool) {
	home, ok := a.projectByID(strings.TrimSpace(homeID))
	if !ok {
		return Project{}, Bot{}, false
	}
	bot, ok := botByKey(home, botID)
	if !ok {
		return Project{}, Bot{}, false
	}
	return home, bot, true
}
