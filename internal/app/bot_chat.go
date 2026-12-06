package app

// This file is the bot chat's prompt composition (docs/project-bot.md 3, 7).
// A role=bot chat has exactly one owner: the sidecar started by
// startChatOrchestrator, under the bot prompt. The bot runtime and its event
// turns run on the host; the GUI only composes the prompt for the bot chat it
// draws and sends typed turns through the ordinary chat send path.

import (
	"strings"
	"time"

	"jijm/internal/bot"
	"jijm/internal/claude"
)

// botChatPromptBase composes the bot chat's sidecar prompt and working
// directory. The prompt is the bot system prompt (instructions, project scene
// and the capped memory core) rather than the supervisor prompt: a bot chat
// delegates through jijm_bot tools and never runs workers itself. The snapshot
// is captured on the UI thread, like every other bot read; if the project row
// is not loaded yet the prompt still names the bot and skips the scene instead
// of falling back to the supervisor prompt.
func (a *App) botChatPromptBase(c *chatState) (string, string, *Project) {
	now := time.Now()
	projectID := ""
	botID := ""
	if c != nil {
		projectID = strings.TrimSpace(c.meta.ProjectID)
		botID = normalizeChatRef(c.meta.BotID)
	}
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	var project *Project
	if p, ok := a.projectByID(projectID); ok {
		project = &p
	}
	recentHistory := botRecentConversationText(c)
	if snap, err := a.botRunSnapshot(projectID, botID, now); err == nil {
		parts := botPromptPartsFor(snap, bot.RunRequest{})
		parts.RecentHistory = recentHistory
		return botSystemPrompt(snap, parts), snap.Cwd, project
	}
	record := DefaultBot(projectID, now)
	if project != nil {
		if stored, ok := botByKeyFold(*project, botID); ok {
			record = stored
		}
	}
	snap := BotRunSnapshot{
		ProjectID: projectID,
		Bot:       record,
		Cwd:       chatSidecarCwd(a.cwd, project, a.localDeviceID()),
		Now:       now,
	}
	if project != nil {
		snap.ProjectName = project.Name
	}
	return botSystemPrompt(snap, botPromptParts{RecentHistory: recentHistory}), snap.Cwd, project
}

// botRecentConversationText renders the tail of a bot chat's own local
// messages so each isolated bot turn sees fresh, structured recent context
// without intermediate progress chatter crowding out real messages.
func botRecentConversationText(c *chatState) string {
	if c == nil || len(c.items) == 0 {
		return ""
	}
	return formatBotRecentHistory(c.items, claude.StripDSML)
}

// botTurnText is the model-facing text of one turn typed into a bot chat. The
// exact local time travels with the turn so the system prompt scene can stay a
// stable, cacheable prefix and the bot can still answer "现在几点" and judge
// which day "today" means. A work chat is unchanged.
func botTurnText(role, text string, now time.Time) string {
	if normalizeChatRole(role) != ChatRoleBot {
		return text
	}
	return "Current time: " + now.Format(time.RFC3339) + "\n\n" + text
}

// botChatRuntimePrefs is the Bot record's model and effort. A bot chat with no
// per-chat choice inherits them, so the unified sidecar runs the model the bot
// was configured with instead of the global default.
func (a *App) botChatRuntimePrefs(c *chatState) (model, effort string) {
	if c == nil {
		return "", ""
	}
	project, ok := a.projectByID(strings.TrimSpace(c.meta.ProjectID))
	if !ok {
		return "", ""
	}
	botID := normalizeChatRef(c.meta.BotID)
	if botID == "" {
		botID = normalizeChatRef(project.ID)
	}
	record, ok := botByKeyFold(project, botID)
	if !ok {
		return "", ""
	}
	return strings.TrimSpace(record.Model), strings.TrimSpace(record.Effort)
}
