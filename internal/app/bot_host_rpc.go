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
		hostID = strings.TrimSpace(a.localExecutionHostID())
	}
	if hostID == "" {
		return nil, errors.New("本机 host 未连接")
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
