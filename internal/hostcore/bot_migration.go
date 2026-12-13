package hostcore

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"jijm/internal/core"
	"jijm/internal/localstore"
)

// botHomeIDFor is the deterministic home id of one migrated bot. A rerun
// after a crash finds the same row instead of minting a second home.
func botHomeIDFor(projectID, botID string) string {
	sum := sha256.Sum256([]byte("jijm.bot.home\x1f" + projectID + "\x1f" + core.NormalizeChatRef(botID)))
	return hex.EncodeToString(sum[:8])
}

// MigrateProjectBots moves every local project's bot records into standalone
// BotHome rows and assigns the project's default bot as its owner. Chats keep
// their ids: a bot chat moves to its home, and the bot's work chats name it as
// their parent. It is idempotent: a complete project has no bot list and is
// skipped, and every home id is derived from the bot it came from.
func MigrateProjectBots(docs *localstore.Service) (int, error) {
	if docs == nil {
		return 0, nil
	}
	device := docs.DeviceID()
	projects := docs.ProjectList()
	existing := make(map[string]bool, len(projects))
	for _, project := range projects {
		existing[project.ID] = true
	}
	chats := docs.ChatList()

	homes := make(map[string]string)
	mainChats := make(map[string]string)
	created := 0
	for _, project := range projects {
		if project.BotHome || !runtimeProjectLocal(project, device) {
			continue
		}
		bots := core.ProjectBots(project)
		if len(bots) == 0 {
			continue
		}
		projectID := strings.TrimSpace(project.ID)
		primary := ""
		for _, bot := range bots {
			key := core.NormalizeChatRef(bot.Key())
			if key == "" {
				continue
			}
			homeID := botHomeIDFor(projectID, key)
			homes[projectID+"\x1f"+key] = homeID
			record := bot.Clone()
			record.ProjectID = homeID
			if strings.TrimSpace(record.ID) == "" {
				record.ID = key
			}
			name := strings.TrimSpace(record.Name)
			if name == "" {
				name = core.BotDefaultName
			}
			hostID := botChatHost(chats, projectID, homeID, key)
			if hostID == "" {
				hostID = strings.TrimSpace(project.HostID)
			}
			if hostID == "" {
				hostID = device
			}
			home := core.Project{
				ID: homeID, Name: name, HostID: hostID, Created: record.Created,
				BotHome: true, Bots: []core.Bot{record},
			}
			if err := docs.UpsertProject(home); err != nil {
				return created, err
			}
			if !existing[homeID] {
				existing[homeID] = true
				created++
			}
			if chat := botChat(chats, projectID, homeID, key); chat != nil {
				mainChats[projectID+"\x1f"+key] = chat.ID
			}
			if key == core.NormalizeChatRef(projectID) {
				primary = key
			}
		}
		if primary == "" && len(bots) > 0 {
			if key := core.NormalizeChatRef(bots[0].Key()); key != "" {
				primary = key
			}
		}
	}
	homesByProject := make(map[string]map[string]string)
	for pair, homeID := range homes {
		parts := strings.SplitN(pair, "\x1f", 2)
		if len(parts) != 2 {
			continue
		}
		if homesByProject[parts[0]] == nil {
			homesByProject[parts[0]] = make(map[string]string)
		}
		homesByProject[parts[0]][parts[1]] = homeID
	}

	for _, chat := range chats {
		if core.ChatRoleOf(chat) != core.ChatRoleBot {
			continue
		}
		projectID := strings.TrimSpace(chat.ProjectID)
		key := core.NormalizeChatRef(chat.BotID)
		if key == "" {
			key = core.NormalizeChatRef(projectID)
		}
		homeID := homesByProject[projectID][key]
		if homeID == "" {
			continue
		}
		if chat.ProjectID == homeID && core.NormalizeChatRef(chat.BotID) == key &&
			strings.TrimSpace(chat.HostID) != "" {
			continue
		}
		next := chat
		next.ProjectID = homeID
		next.BotID = key
		if strings.TrimSpace(next.HostID) == "" {
			next.HostID = device
		}
		if err := docs.UpdateChatFields(next); err != nil {
			return created, err
		}
	}

	for _, chat := range chats {
		if core.ChatRoleOf(chat) != core.ChatRoleWork || strings.TrimSpace(chat.ParentChat) != "" {
			continue
		}
		projectID := strings.TrimSpace(chat.ProjectID)
		key := core.NormalizeChatRef(chat.BotID)
		parent := mainChats[projectID+"\x1f"+key]
		if parent == "" || parent == chat.ID {
			continue
		}
		next := chat
		next.ParentChat = parent
		if err := docs.UpdateChatFields(next); err != nil {
			return created, err
		}
	}

	for _, project := range projects {
		if project.BotHome || !runtimeProjectLocal(project, device) {
			continue
		}
		if homesByProject[project.ID] == nil {
			continue
		}
		next := project
		ownerHome := strings.TrimSpace(next.OwnerHomeID)
		ownerBot := core.NormalizeChatRef(next.OwnerBotID)
		if migrated := homesByProject[ownerHome][ownerBot]; migrated != "" {
			ownerHome = migrated
		}
		if ownerHome == "" && ownerBot == "" {
			if homeID := homesByProject[project.ID][project.ID]; homeID != "" {
				ownerHome, ownerBot = homeID, core.NormalizeChatRef(project.ID)
			}
		}
		next.Bots = []core.Bot{}
		next.Bot = nil
		next.OwnerHomeID, next.OwnerBotID = ownerHome, ownerBot
		if err := docs.UpsertProject(next); err != nil {
			return created, err
		}
	}

	migrated := make(map[string]string)
	for projectID, byBot := range homesByProject {
		for key, homeID := range byBot {
			migrated[projectID+"\x1f"+key] = homeID
		}
	}
	projects = docs.ProjectList()
	byID := make(map[string]core.Project, len(projects))
	for _, project := range projects {
		byID[project.ID] = project
	}
	for _, project := range projects {
		if project.BotHome {
			continue
		}
		ownerHome := strings.TrimSpace(project.OwnerHomeID)
		ownerBot := core.NormalizeChatRef(project.OwnerBotID)
		if ownerHome == "" || ownerBot == "" {
			continue
		}
		if home, ok := byID[ownerHome]; ok && home.BotHome {
			continue
		}
		if migratedHome := migrated[ownerHome+"\x1f"+ownerBot]; migratedHome != "" {
			ownerHome = migratedHome
		} else {
			candidate := botHomeIDFor(ownerHome, ownerBot)
			home, ok := byID[candidate]
			if !ok || !home.BotHome {
				continue
			}
			if _, ok := core.FindBot(home, ownerBot); !ok {
				continue
			}
			ownerHome = candidate
		}
		next := project
		next.OwnerHomeID = ownerHome
		if err := docs.UpsertProject(next); err != nil {
			return created, err
		}
	}
	return created, nil
}

func botChat(chats []core.Chat, projectID, homeID, key string) *core.Chat {
	for i := range chats {
		chat := chats[i]
		if core.ChatRoleOf(chat) != core.ChatRoleBot {
			continue
		}
		if chat.ProjectID != projectID && chat.ProjectID != homeID {
			continue
		}
		botID := core.NormalizeChatRef(chat.BotID)
		if botID == "" && key == core.NormalizeChatRef(projectID) {
			return &chats[i]
		}
		if botID == key {
			return &chats[i]
		}
	}
	return nil
}

func botChatHost(chats []core.Chat, projectID, homeID, key string) string {
	if chat := botChat(chats, projectID, homeID, key); chat != nil {
		return strings.TrimSpace(chat.HostID)
	}
	return ""
}
