package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

// workProjects is the project list without standalone bots' storage homes.
func (a *App) workProjects() []Project { return core.WorkProjects(a.projects) }

// createStandaloneBot creates a bot whose storage home is its own BotHome
// project: a chat and memory namespace with no directory. Work projects are
// assigned to it afterwards, and each keeps its own files, chats and memory.
// The home row and the bot's chat are written in order; a chat that cannot be
// created removes the row again, so no half-created bot is left behind.
func (a *App) createStandaloneBot(name, instructions, model string) (Bot, Chat, error) {
	home, err := core.NewBotHome(cleanName(name), instructions, model, time.Now())
	if err != nil {
		return Bot{}, Chat{}, err
	}
	written, err := a.writeProjectList(func(projects []Project) ([]Project, error) {
		for _, project := range projects {
			if project.ID == home.ID {
				return nil, fmt.Errorf("app: project id %q is already used", home.ID)
			}
		}
		return append(projects, home), nil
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

// deleteStandaloneBotLocal is the local-store counterpart of bot.delete for
// direct docStore tests without a paired host connection.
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
		err := a.persistChatsNow(ctx)
		cancel()
		if err != nil {
			restoreChatArchives(toArchive)
			return remote.BotDeleteResult{}, err
		}
	}

	var unassigned []string
	_, err := a.writeProjectList(func(projects []Project) ([]Project, error) {
		out := make([]Project, 0, len(projects))
		for _, project := range projects {
			if strings.TrimSpace(project.ID) == homeID {
				continue
			}
			if !project.BotHome && strings.TrimSpace(project.OwnerHomeID) == homeID &&
				normalizeChatRef(project.OwnerBotID) == key {
				project.OwnerHomeID, project.OwnerBotID = "", ""
				unassigned = append(unassigned, project.ID)
			}
			out = append(out, project)
		}
		return out, nil
	})
	if err != nil {
		restoreChatArchives(toArchive)
		if len(toArchive) > 0 {
			restoreCtx, restoreCancel := context.WithTimeout(context.Background(), readTimeout)
			_ = a.persistChatsNow(restoreCtx)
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

// removeProjectRow rolls a failed standalone create back. The projects document
// is the only thing the create wrote before the chat failed.
func (a *App) removeProjectRow(projectID string) {
	_, _ = a.writeProjectList(func(projects []Project) ([]Project, error) {
		out := make([]Project, 0, len(projects))
		for _, project := range projects {
			if project.ID != projectID {
				out = append(out, project)
			}
		}
		return out, nil
	})
}

// assignBotOwner moves one work project under a bot, or clears the assignment
// when both ids are empty so the project's own primary bot owns it again. The
// project's bot list is untouched: existing bots stay collaborators.
func (a *App) assignBotOwner(projectID, homeID, botID string) error {
	projectID = strings.TrimSpace(projectID)
	homeID = strings.TrimSpace(homeID)
	botID = normalizeChatRef(botID)
	_, err := a.writeProjectList(func(projects []Project) ([]Project, error) {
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
			return nil, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
		}
		var homeProject *Project
		if homeID != "" {
			if home < 0 {
				return nil, fmt.Errorf("%w: %q", ErrBotProjectMissing, homeID)
			}
			homeProject = &projects[home]
		}
		if err := core.SetProjectOwner(&projects[target], homeProject, botID); err != nil {
			return nil, err
		}
		return projects, nil
	})
	return err
}

// writeProjectList reads the documented project list, applies one change and
// writes it back, then installs the written list. It is the synchronous
// counterpart of saveProjectsList for a create or an ownership change whose
// caller reads the result immediately.
func (a *App) writeProjectList(change func([]Project) ([]Project, error)) ([]Project, error) {
	if a.projectSaving {
		return nil, fmt.Errorf("app: a project save is already running")
	}
	store := a.docStore()
	if store == nil {
		return nil, fmt.Errorf("%w: the workspace document is not open", remote.ErrNotReady)
	}
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	projects, version, err := LoadProjects(ctx, store)
	if err != nil {
		return nil, err
	}
	next, err := change(cloneProjects(projects))
	if err != nil {
		return nil, err
	}
	result, err := SaveProjects(ctx, store, next, version, projects)
	if err != nil {
		return nil, err
	}
	a.projectsBaseline = cloneProjects(result.Items)
	a.applyProjects(result.Items, result.Version)
	a.projectsLoaded = true
	if result.Conflicts > 0 {
		a.notify("项目列表已与远端合并，冲突项以远端为准", false)
	}
	return result.Items, nil
}

// projectInList finds one row in a project list.
func projectInList(projects []Project, id string) (Project, bool) {
	id = strings.TrimSpace(id)
	for _, project := range projects {
		if strings.TrimSpace(project.ID) == id {
			return project, true
		}
	}
	return Project{}, false
}

// projectOwnerName is what a project's current owner is called in the manager:
// the owning bot's name, or the implicit primary's default.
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

// managedBot resolves the bot a manager dialog is about.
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

// projectPrimaryBotName names the project's own primary bot. It is the
// collaborator an assignment never removes.
func projectPrimaryBotName(project Project) string {
	if bot, ok := botByKey(project, normalizeChatRef(project.ID)); ok {
		return botEntryName(bot, nil)
	}
	return BotDefaultName
}

// botIsProjectMember reports whether the bot is one of this project's own
// bots, which keeps its access to the project whatever the owner is.
func botIsProjectMember(project Project, homeID, botID string) bool {
	if strings.TrimSpace(project.ID) != strings.TrimSpace(homeID) {
		return false
	}
	_, ok := botByKey(project, botID)
	return ok
}
