package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"jijm/internal/remote"
)

// botHostLink is the live link to the host that runs a bot. An empty host uses
// this window's local execution host.
func (a *App) botHostLink(hostID string) (*remoteChatLink, error) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		if a.mobileMode {
			hostID = strings.TrimSpace(a.mobilePrimaryHostID())
		} else {
			hostID = strings.TrimSpace(a.localExecutionHostID())
		}
	}
	if hostID == "" {
		return nil, errors.New("host 未连接")
	}
	link := a.remoteChatLinkForHost(hostID)
	if link == nil {
		return nil, errors.New("host 未连接")
	}
	return link, nil
}

// submitStandaloneBot creates a standalone bot on the local execution host.
// The host is the only writer: it mints the home, the bot record and the bot
// chat, and publishes them through the normal projection.
func (a *App) submitStandaloneBot(name, instructions, model string, done func(Chat, error)) {
	hostID := strings.TrimSpace(a.localExecutionHostID())
	link, err := a.botHostLink(hostID)
	if err != nil {
		done(Chat{}, err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var result remote.BotCreateResult
		err := link.Call(ctx, "bot.create", map[string]any{
			"project_id": "", "name": name, "instructions": instructions, "model": model,
		}, &result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if err != nil {
				done(Chat{}, err)
				return
			}
			meta := Chat{
				ID: result.ChatID, Title: result.Name, ProjectID: result.ProjectID,
				Role: ChatRoleBot, BotID: result.BotID, HostID: hostID,
			}
			if a.chatByID(result.ChatID) == nil {
				c := a.freshChatState(result.Name, result.ProjectID)
				c.meta = meta
				c.meta.Host = a.hostDisplayName(hostID)
				a.chats = append(a.chats, c)
				a.syncChats()
				a.publishUI()
			}
			done(meta, nil)
		})
	}()
}

// submitBotOwnerChange assigns, transfers or clears one project's owner on the
// host that holds the project. Both ids empty clears the assignment.
func (a *App) submitBotOwnerChange(projectID, homeID, botID string, done func(error)) {
	project, ok := a.projectByID(strings.TrimSpace(projectID))
	if !ok {
		done(ErrBotProjectMissing)
		return
	}
	hostID := strings.TrimSpace(project.HostID)
	if hostID == "" {
		hostID = strings.TrimSpace(a.localExecutionHostID())
	}
	link, err := a.botHostLink(hostID)
	if err != nil {
		done(err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var result remote.BotOwnerResult
		err := link.Call(ctx, "bot.owner", map[string]any{
			"project_id": projectID, "home_id": homeID, "bot_id": botID,
		}, &result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if err != nil {
				done(err)
				return
			}
			for i := range a.projects {
				if a.projects[i].ID != projectID {
					continue
				}
				a.projects[i].OwnerHomeID, a.projects[i].OwnerBotID = result.HomeID, result.BotID
				break
			}
			a.publishUI()
			done(nil)
		})
	}()
}

// botProjectChoices lists the real work projects the bot's execution host can
// run: storage homes, unloaded rows and projects bound elsewhere are out.
func (a *App) botProjectChoices(homeID string) []Project {
	home, ok := a.projectByID(strings.TrimSpace(homeID))
	hostID := ""
	if ok {
		hostID = strings.TrimSpace(home.HostID)
	}
	if hostID == "" {
		hostID = strings.TrimSpace(a.localExecutionHostID())
	}
	out := make([]Project, 0, len(a.projects))
	for _, project := range a.projects {
		if project.BotHome || strings.TrimSpace(project.ID) == "" ||
			strings.TrimSpace(project.Path) == "" {
			continue
		}
		if machine := strings.TrimSpace(project.Machine); machine != "" && machine != "local" {
			continue
		}
		if bound := strings.TrimSpace(project.HostID); bound != "" && bound != hostID {
			continue
		}
		out = append(out, project)
	}
	return out
}

// submitBotDelete deletes a standalone bot home on its execution host and
// applies the returned unassignments and archived chats to the app projection.
func (a *App) submitBotDelete(homeID, botID string, done func(error)) {
	homeID = strings.TrimSpace(homeID)
	botID = normalizeChatRef(botID)
	home, ok := a.projectByID(homeID)
	if !ok || !home.BotHome {
		if done != nil {
			done(ErrBotProjectMissing)
		}
		return
	}
	hostID := strings.TrimSpace(home.HostID)
	if hostID == "" {
		if chat := a.botChatForBot(homeID, botID); chat != nil {
			hostID = strings.TrimSpace(chat.meta.HostID)
		}
	}
	if hostID == "" {
		hostID = strings.TrimSpace(a.localExecutionHostID())
	}
	link, err := a.botHostLink(hostID)
	if err != nil {
		if done != nil {
			done(err)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var result remote.BotDeleteResult
		err := link.Call(ctx, "bot.delete", map[string]any{
			"home_id": homeID, "bot_id": botID,
		}, &result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if err != nil {
				if done != nil {
					done(err)
				}
				return
			}
			a.applyBotDeleted(result)
			if done != nil {
				done(nil)
			}
		})
	}()
}

// applyBotDeleted removes a deleted bot home from the live projection, clears
// project ownership references, marks its chats archived, and moves away from
// an open chat or subview that belonged to it.
func (a *App) applyBotDeleted(result remote.BotDeleteResult) {
	homeID := strings.TrimSpace(result.HomeID)
	botID := normalizeChatRef(result.BotID)
	if a.projection != nil {
		a.projection.DeleteBotHome(homeID, botID, result.ArchivedChatIDs...)
	}
	nextProjects := make([]Project, 0, len(a.projects))
	for _, project := range a.projects {
		if strings.TrimSpace(project.ID) == homeID {
			continue
		}
		if strings.TrimSpace(project.OwnerHomeID) == homeID &&
			(botID == "" || normalizeChatRef(project.OwnerBotID) == botID) {
			project.OwnerHomeID, project.OwnerBotID = "", ""
		}
		nextProjects = append(nextProjects, project)
	}
	a.projects = nextProjects
	if a.selectedProjectID == homeID {
		a.selectedProjectID = ""
	}

	archived := make(map[string]bool, len(result.ArchivedChatIDs))
	for _, id := range result.ArchivedChatIDs {
		if id = strings.TrimSpace(id); id != "" {
			archived[id] = true
		}
	}
	nowMS := time.Now().UnixMilli()
	for _, c := range a.chats {
		if c == nil || c.meta.ArchivedAt > 0 {
			continue
		}
		matchBotChat := ChatRoleOf(c.meta) == ChatRoleBot &&
			strings.TrimSpace(c.meta.ProjectID) == homeID &&
			(botID == "" || normalizeChatRef(c.meta.BotID) == botID || normalizeChatRef(c.meta.BotID) == "")
		if archived[c.meta.ID] || matchBotChat {
			c.meta.ArchivedAt = nowMS
		}
	}

	if a.botProjectsDialog.open && a.botProjectsDialog.homeID == homeID {
		a.botProjectsDialog = botProjectsDialogState{}
	}
	if a.botSurface.memoryOpen && a.botSurface.memoryProjectID == homeID {
		a.closeBotMemory()
	}
	active := a.active()
	if active == nil || chatArchived(active) || strings.TrimSpace(active.meta.ProjectID) == homeID {
		var newest *chatState
		for _, c := range a.chats {
			if c == nil || chatArchived(c) {
				continue
			}
			if newest == nil || newerChat(c, newest) {
				newest = c
			}
		}
		if newest != nil {
			a.selectChat(newest.meta.ID)
		} else {
			a.activeChatID = ""
		}
	}
	a.syncChats()
	a.publishUI()
}
