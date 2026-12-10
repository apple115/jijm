package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/memory"
)

// EnsureBotChat returns one bot's bot chat, creating it when the bot has
// none. The chat has role=bot, bot_id set to the bot's Key, no parent, the
// bot's name as its title and the fixed auto permission mode. It goes through
// the ordinary chat creation and persistence path (freshChatState + syncChats
// + saveChats), so it is written to jijm.chats like any other chat.
//
// A bot chat never exists without its record: the primary bot is created with
// the v1 default through ensureProjectBotRecord when the project has none,
// while any other bot id must already exist (a new one is made by CreateBot).
// An unknown non-primary id is a deleted bot, so it is refused instead of
// inventing a chat for it.
//
// Both halves are idempotent: a second call returns the same chat with
// created=false. An older bot chat stored as empty or dontAsk migrates to auto
// on the way out; an auto chat is left untouched.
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
		// A bot chat written before Chat.BotID existed belongs to the
		// primary; adopt it instead of creating a duplicate.
		c = a.legacyBotChat(projectID)
	}
	if c != nil {
		changed := false
		if normalizeChatRef(c.meta.BotID) != normalizeChatRef(key) {
			c.meta.BotID = key
			changed = true
		}
		// The bot has no permission setting: it always runs with the auto
		// mode. An older bot chat stored as empty or dontAsk migrates here.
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
	// Bot chats keep Claude Code and inherit the bot record's effort rather
	// than the new-chat defaults: their prompt and tools are bound to that CLI,
	// and editing the record still changes what its chat runs.
	c.meta.Engine = ""
	c.meta.Effort = ""
	// The bot chat always runs the auto permission mode.
	c.meta.Mode = "auto"
	a.bindNewChatHost(c, projectID, "")
	a.chats = append(a.chats, c)
	a.syncChats()
	a.saveChats()
	return c.meta, true, nil
}

// EnsureProjectBotChat is the primary bot's chat: the compatibility entry
// point for callers that predate per-bot chats.
func (a *App) EnsureProjectBotChat(projectID string) (Chat, bool, error) {
	return a.EnsureBotChat(projectID, projectID)
}

// ensureProjectBotRecord returns the project's primary bot record, creating
// the v1 default when the loaded project row has none. The create goes through
// EnsureProjectBot, the documented create path, so the record is written with
// its project row through the ordinary projects document and a concurrent
// project save merges instead of dropping it. Either way the record is adopted
// into the loaded list, so a repeated call reads it back without another
// document round trip. A store that is unavailable or fails still leaves the
// bot usable with the defaults; the next project save then carries the record
// it was given, because the doc layer only writes a record it is handed and
// never erases a stored one.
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

// ensureBotRecord returns one bot's record. An empty botID or the project id
// names the primary, which is created on demand; any other id must already
// exist in the project's list (or in the document, when the loaded row is
// older than a concurrent create). A missing non-primary id is a deleted bot
// and is refused.
func (a *App) ensureBotRecord(project Project, projectID, botID string) (Bot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" || botID == normalizeChatRef(projectID) {
		return a.ensureProjectBotRecord(project, projectID), nil
	}
	if bot, ok := botByKeyFold(project, botID); ok {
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

// botByKeyFold resolves one record of a loaded project by its Key, ignoring
// case. It is the lookup behind a chat's BotID, so a hand-edited upper-case id
// still finds its record.
func botByKeyFold(project Project, key string) (Bot, bool) {
	key = normalizeChatRef(key)
	if key == "" {
		return Bot{}, false
	}
	for _, bot := range ProjectBots(project) {
		if normalizeChatRef(bot.Key()) == key {
			return bot, true
		}
	}
	return Bot{}, false
}

// cloneBotList detaches a bot list from its backing array.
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

// adoptProjectBots installs a whole bot list on the loaded project row, and on
// the save baseline when that already holds the row, so a later project save
// does not read the list as a local-only change. The legacy Bot alias is
// refreshed to the list's primary record. It writes no document: the caller
// already did.
func (a *App) adoptProjectBots(projectID string, bots []Bot) {
	a.mutateProjectBots(projectID, func([]Bot) []Bot { return bots })
}

// adoptProjectBot replaces the entry with the same Key in the loaded bot list
// (appending when the list does not hold it yet) and refreshes the legacy
// alias. It writes no document: the create path already did.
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

// mutateProjectBots applies one list edit to both the loaded projects and the
// save baseline, keeping the legacy alias equal to the primary record.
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

// botChatForBot finds one bot's bot chat in the loaded chat list. The match is
// exact on the project and the bot id: a chat of another bot, a work chat and
// the person's chats are not candidates.
func (a *App) botChatForBot(projectID, botID string) *chatState {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if projectID == "" || botID == "" {
		return nil
	}
	for _, c := range a.chats {
		if c == nil || ChatRoleOf(c.meta) != ChatRoleBot {
			continue
		}
		if strings.TrimSpace(c.meta.ProjectID) != projectID {
			continue
		}
		if normalizeChatRef(c.meta.BotID) == botID {
			return c
		}
	}
	return nil
}

// legacyBotChat finds a role=bot chat written before Chat.BotID existed. Only
// the primary may adopt one.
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

// botChatForProject finds the project's primary bot chat in the loaded chat
// list. It is the compatibility entry point for callers that predate per-bot
// chats: the primary's exact chat first, a legacy chat with no bot id second,
// and the first bot chat of the project as the last resort.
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

// botRunSnapshot captures everything the bot chat's prompt may read. It is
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
	bot, ok := botByKeyFold(project, botID)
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
		chats = append(chats, botToolBoardChat(c))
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
		Board:          BuildBoard(projectID, botID, chats, botToolBoardRuns(a.runs)),
		Chats:          chats,
		Terminals:      a.botProjectTerminals(project),
		Goals:          goals,
		MemoryCore:     core,
	}, nil
}

// botMemorySnapshot reads one bot's core and active goals. A memory store that
// cannot be opened yields an empty core rather than failing the prompt: memory
// is an aid.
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
