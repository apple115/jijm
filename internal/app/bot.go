package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
)

func (a *App) EnsureBotChat(projectID, botID string) (Chat, bool, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if err := validateBotProjectID(projectID); err != nil {
		return Chat{}, false, err
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return Chat{}, false, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	bot, err := a.ensureBotRecord(project, projectID, botID)
	if err != nil {
		return Chat{}, false, err
	}
	key := bot.Key()
	c := a.botChatForBot(projectID, key)
	if c == nil && normalizeChatRef(key) == normalizeChatRef(projectID) {

		c = a.legacyBotChat(projectID)
	}
	if c != nil {
		changed := false
		if normalizeChatRef(c.meta.BotID) != normalizeChatRef(key) {
			c.meta.BotID = key
			changed = true
		}

		if c.meta.Mode != "auto" {
			c.meta.Mode = "auto"
			changed = true
		}
		if changed {
			a.saveChats()
		}
		return c.meta, false, nil
	}
	title := strings.TrimSpace(bot.Name)
	if title == "" {
		title = BotDefaultName
	}
	c = a.freshChatState(title, projectID)
	c.meta.Role = ChatRoleBot
	c.meta.BotID = key
	c.meta.ParentChat = ""

	c.meta.Engine = ""
	c.meta.Effort = ""

	c.meta.Mode = "auto"
	a.bindNewChatHost(c, projectID, "")
	a.chats = append(a.chats, c)
	a.syncChats()
	a.saveChats()
	return c.meta, true, nil
}

func (a *App) EnsureProjectBotChat(projectID string) (Chat, bool, error) {
	projectID = strings.TrimSpace(projectID)
	if project, ok := a.projectByID(projectID); ok {
		if home, botID := core.ProjectOwner(project); home != "" {
			return a.EnsureBotChat(home, botID)
		}
	}
	return a.EnsureBotChat(projectID, projectID)
}

func (a *App) ensureProjectBotRecord(project Project, projectID string) Bot {
	if bot, ok := projectBot(project); ok {
		return bot
	}
	bot := DefaultBot(projectID, time.Now())
	if store := a.docStore(); store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		stored, _, err := EnsureProjectBot(ctx, store, projectID, time.Now())
		cancel()
		if err == nil {
			bot = stored
		}
	}
	a.adoptProjectBot(projectID, bot)
	return bot
}

func (a *App) ensureBotRecord(project Project, projectID, botID string) (Bot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" || botID == normalizeChatRef(projectID) {
		return a.ensureProjectBotRecord(project, projectID), nil
	}
	if bot, ok := core.FindBot(project, botID); ok {
		return bot, nil
	}
	if store := a.docStore(); store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		bots, err := ListBots(ctx, store, projectID)
		cancel()
		if err == nil {
			for _, bot := range bots {
				if normalizeChatRef(bot.Key()) != botID {
					continue
				}
				a.adoptProjectBot(projectID, bot)
				return bot, nil
			}
		}
	}
	return Bot{}, fmt.Errorf("%w: %q", ErrProjectBotMissing, botID)
}

func cloneBotList(bots []Bot) []Bot {
	if bots == nil {
		return nil
	}
	out := make([]Bot, len(bots))
	for i, bot := range bots {
		out[i] = bot.Clone()
	}
	return out
}

func (a *App) adoptProjectBots(projectID string, bots []Bot) {
	a.mutateProjectBots(projectID, func([]Bot) []Bot { return bots })
}

func (a *App) adoptProjectBot(projectID string, bot Bot) {
	key := normalizeChatRef(bot.Key())
	a.mutateProjectBots(projectID, func(current []Bot) []Bot {
		out := cloneBotList(current)
		for j := range out {
			if normalizeChatRef(out[j].Key()) == key {
				out[j] = bot.Clone()
				return out
			}
		}
		return append(out, bot.Clone())
	})
}

func (a *App) mutateProjectBots(projectID string, mutate func([]Bot) []Bot) {
	for _, list := range [][]Project{a.projects, a.projectsBaseline} {
		for i := range list {
			if strings.TrimSpace(list[i].ID) != projectID {
				continue
			}
			next := mutate(list[i].Bots)
			list[i].Bots = next
			var alias *Bot
			for _, bot := range next {
				if normalizeChatRef(bot.Key()) == normalizeChatRef(projectID) {
					stored := bot.Clone()
					alias = &stored
					break
				}
			}
			list[i].Bot = alias
		}
	}
}

type botChatKey struct {
	projectID string
	botID     string
}

func (a *App) rebuildBotChatIndex() {
	if a.botChatIndex == nil {
		a.botChatIndex = make(map[botChatKey]int)
	} else {
		clear(a.botChatIndex)
	}
	for i, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		projectID := strings.TrimSpace(c.meta.ProjectID)
		botID := normalizeChatRef(c.meta.BotID)
		if projectID == "" || botID == "" {
			continue
		}
		key := botChatKey{projectID: projectID, botID: botID}
		if _, exists := a.botChatIndex[key]; !exists {
			a.botChatIndex[key] = i
		}
	}
}

func (a *App) botChatForBot(projectID, botID string) *chatState {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if projectID == "" || botID == "" || len(a.chats) == 0 {
		return nil
	}
	key := botChatKey{projectID: projectID, botID: botID}
	if a.botChatIndex != nil {
		if idx, ok := a.botChatIndex[key]; ok && idx >= 0 && idx < len(a.chats) {
			if c := a.chats[idx]; c != nil &&
				ChatRoleOf(c.meta) == ChatRoleBot &&
				strings.TrimSpace(c.meta.ProjectID) == projectID &&
				normalizeChatRef(c.meta.BotID) == botID {
				return c
			}
		}
	}
	a.rebuildBotChatIndex()
	if idx, ok := a.botChatIndex[key]; ok && idx >= 0 && idx < len(a.chats) {
		return a.chats[idx]
	}
	return nil
}

func (a *App) legacyBotChat(projectID string) *chatState {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	for _, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) != projectID {
			continue
		}
		if normalizeChatRef(c.meta.BotID) == "" {
			return c
		}
	}
	return nil
}

func (a *App) botChatForProject(projectID string) *chatState {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	if c := a.botChatForBot(projectID, projectID); c != nil {
		return c
	}
	if c := a.legacyBotChat(projectID); c != nil {
		return c
	}
	for _, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) == projectID {
			return c
		}
	}
	return nil
}

func (a *App) botRunSnapshot(projectID, botID string, now time.Time) (BotRunSnapshot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = projectID
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return BotRunSnapshot{}, fmt.Errorf("%w: %q", ErrBotProjectMissing, projectID)
	}
	botChat := a.botChatForBot(projectID, botID)
	if botChat == nil {
		return BotRunSnapshot{}, fmt.Errorf("app: project %q has no bot chat for bot %q",
			projectID, botID)
	}
	bot, ok := core.FindBot(project, botID)
	if !ok {
		if normalizeChatRef(botID) != normalizeChatRef(projectID) {
			return BotRunSnapshot{}, fmt.Errorf("%w: %q", ErrProjectBotMissing, botID)
		}
		bot = DefaultBot(projectID, now)
	}
	chats := make([]BoardChat, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil {
			continue
		}
		chats = append(chats, a.botToolBoardChat(c))
	}
	core, goals := botMemorySnapshot(projectID, botID)
	model := strings.TrimSpace(bot.Model)
	if model == "" {
		model = strings.TrimSpace(botChat.meta.Model)
	}
	cwd := chatSidecarCwd(a.cwd, &project, a.localDeviceID())
	var peers []Bot
	for _, candidate := range ProjectBots(project) {
		if normalizeChatRef(candidate.Key()) == normalizeChatRef(bot.Key()) {
			continue
		}
		peers = append(peers, candidate)
	}
	return BotRunSnapshot{
		ProjectID:      projectID,
		ProjectName:    project.Name,
		Bot:            bot,
		PeerBots:       peers,
		BotChat:        botChat.meta,
		Cwd:            cwd,
		Model:          model,
		Effort:         bot.Effort,
		PermissionMode: permissionModeForChat(botChat.meta),
		Now:            now,
		Board:          BuildBotBoard(a.projects, projectID, botID, chats, botToolBoardRuns(a.runs)),
		Chats:          chats,
		Goals:          goals,
		MemoryCore:     core,
	}, nil
}

func botMemorySnapshot(projectID, botID string) (string, []memory.Goal) {
	root, err := BotMemoryRoot()
	if err != nil {
		return "", nil
	}
	store, err := memory.Open(root)
	if err != nil {
		return "", nil
	}
	core, err := store.Core(memory.ScopeProject, projectID, botID)
	if err != nil {
		core = ""
	}
	goals, err := store.ActiveGoals(projectID, botID)
	if err != nil {
		goals = nil
	}
	return core, goals
}
