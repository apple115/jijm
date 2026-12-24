package hostcore

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/model"
)

// CreateProjectBot creates a standalone Bot on this host. A project id, when
// given, assigns that unowned local project to the new bot; the empty id is
// the normal path.
func (r *BotRuntime) CreateProjectBot(projectID, name, instructions, modelName string) (model.BotCreateResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return model.BotCreateResult{}, model.ErrNotReady
	}
	projectID = strings.TrimSpace(projectID)
	var project core.Project
	if projectID != "" {
		target, ok := r.localProject(projectID)
		if !ok {
			return model.BotCreateResult{}, model.ErrUnknownProject
		}
		if target.BotHome {
			return model.BotCreateResult{}, fmt.Errorf("%w: a storage home cannot own a bot", model.ErrBotInvalid)
		}
		if target.OwnerHomeID != "" || target.OwnerBotID != "" {
			return model.BotCreateResult{}, fmt.Errorf("%w: project %q already has an owner", model.ErrBotInvalid, projectID)
		}
		project = target
	}
	homeID, err := r.newBotHomeID()
	if err != nil {
		return model.BotCreateResult{}, err
	}
	cleanName := strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
	if cleanName == "" {
		cleanName = core.BotDefaultName
	}
	if len([]rune(cleanName)) > core.BotNameMaxRunes {
		return model.BotCreateResult{}, fmt.Errorf("%w: bot name exceeds %d characters",
			model.ErrBotInvalid, core.BotNameMaxRunes)
	}
	record := core.Bot{
		ID:             homeID,
		ProjectID:      homeID,
		Name:           cleanName,
		Instructions:   strings.TrimSpace(instructions),
		Model:          strings.TrimSpace(modelName),
		MemoryScope:    core.BotMemoryScopeProject,
		ProactiveLevel: core.BotProactiveQuiet,
		Created:        time.Now().Unix(),
	}
	if err := record.Validate(); err != nil {
		return model.BotCreateResult{}, fmt.Errorf("%w: %v", model.ErrBotInvalid, err)
	}
	home := core.Project{
		ID: homeID, Name: cleanName, HostID: r.cfg.Docs.DeviceID(),
		Created: record.Created, BotHome: true, Bots: []core.Bot{record},
	}
	if err := r.cfg.Docs.UpsertProject(home); err != nil {
		return model.BotCreateResult{}, err
	}
	chat, _, err := r.ensureBotChat(homeID, homeID)
	if err != nil {
		_ = r.cfg.Docs.RemoveProject(homeID)
		return model.BotCreateResult{}, err
	}
	if projectID != "" {
		project.OwnerHomeID, project.OwnerBotID = homeID, homeID
		if err := r.cfg.Docs.UpsertProject(project); err != nil {
			_ = r.cfg.Docs.RemoveProject(homeID)
			_ = r.cfg.Docs.RemoveChat(chat.ID)
			return model.BotCreateResult{}, err
		}
	}
	return model.BotCreateResult{
		BotID: homeID, ProjectID: homeID, ChatID: chat.ID, Name: cleanName,
	}, nil
}

// SetBotOwner assigns one local project to a standalone bot, transfers it, or
// clears the pair. Only this host's projects and homes are eligible.
func (r *BotRuntime) SetBotOwner(projectID, homeID, botID string) (model.BotOwnerResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return model.BotOwnerResult{}, model.ErrNotReady
	}
	projectID = strings.TrimSpace(projectID)
	homeID = strings.TrimSpace(homeID)
	botID = core.NormalizeChatRef(botID)
	if projectID == "" {
		return model.BotOwnerResult{}, model.ErrUnknownProject
	}
	project, ok := r.localProject(projectID)
	if !ok || project.BotHome {
		return model.BotOwnerResult{}, model.ErrUnknownProject
	}
	result := model.BotOwnerResult{ProjectID: projectID}
	if homeID == "" && botID == "" {
		if project.OwnerHomeID == "" && project.OwnerBotID == "" {
			return result, nil
		}
		project.OwnerHomeID, project.OwnerBotID = "", ""
		return result, r.cfg.Docs.UpsertProject(project)
	}
	if homeID == "" || botID == "" {
		return model.BotOwnerResult{}, core.ErrProjectBotMissing
	}
	home, ok := r.localProject(homeID)
	if !ok || !home.BotHome {
		return model.BotOwnerResult{}, core.ErrBotProjectMissing
	}
	bot, ok := core.FindBot(home, botID)
	if !ok {
		return model.BotOwnerResult{}, core.ErrProjectBotMissing
	}
	project.OwnerHomeID, project.OwnerBotID = home.ID, core.NormalizeChatRef(bot.Key())
	result.HomeID, result.BotID = project.OwnerHomeID, project.OwnerBotID
	return result, r.cfg.Docs.UpsertProject(project)
}

// DeleteBot removes a standalone bot home, clears ownership on any projects
// assigned to it, stops its live runtime, and archives its bot and work chats
// without deleting transcripts.
func (r *BotRuntime) DeleteBot(homeID, botID string) (model.BotDeleteResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return model.BotDeleteResult{}, model.ErrNotReady
	}
	homeID = strings.TrimSpace(homeID)
	botID = core.NormalizeChatRef(botID)
	if homeID == "" {
		return model.BotDeleteResult{}, model.ErrUnknownProject
	}
	home, ok := r.localProject(homeID)
	if !ok || !home.BotHome {
		return model.BotDeleteResult{}, model.ErrUnknownProject
	}
	if botID == "" {
		if bots := core.ProjectBots(home); len(bots) == 1 {
			botID = core.NormalizeChatRef(bots[0].Key())
		} else {
			botID = core.NormalizeChatRef(homeID)
		}
	}
	bot, ok := core.FindBot(home, botID)
	if !ok {
		return model.BotDeleteResult{}, core.ErrProjectBotMissing
	}
	key := core.NormalizeChatRef(bot.Key())

	rtKey := botRuntimeKey(homeID, key)
	r.mu.Lock()
	rt := r.runtimes[rtKey]
	delete(r.runtimes, rtKey)
	delete(r.triggers, rtKey)
	r.mu.Unlock()
	if rt != nil {
		_ = rt.Close()
	}

	var unassigned []string
	for _, p := range r.cfg.Docs.ProjectList() {
		if p.BotHome || strings.TrimSpace(p.OwnerHomeID) != homeID ||
			core.NormalizeChatRef(p.OwnerBotID) != key {
			continue
		}
		p.OwnerHomeID, p.OwnerBotID = "", ""
		if err := r.cfg.Docs.UpsertProject(p); err != nil {
			return model.BotDeleteResult{}, err
		}
		unassigned = append(unassigned, p.ID)
	}

	chats := r.cfg.Docs.ChatList()
	botChatIDs := make(map[string]bool)
	var toArchive []core.Chat
	for _, c := range chats {
		if core.ChatRoleOf(c) != core.ChatRoleBot || strings.TrimSpace(c.ProjectID) != homeID {
			continue
		}
		cBot := core.NormalizeChatRef(c.BotID)
		if cBot == key || cBot == "" {
			botChatIDs[strings.TrimSpace(c.ID)] = true
			toArchive = append(toArchive, c)
		}
	}
	for _, c := range chats {
		if core.ChatRoleOf(c) != core.ChatRoleWork {
			continue
		}
		if botChatIDs[strings.TrimSpace(c.ParentChat)] ||
			(strings.TrimSpace(c.ProjectID) == homeID && core.NormalizeChatRef(c.BotID) == key) {
			toArchive = append(toArchive, c)
		}
	}

	nowMS := time.Now().UnixMilli()
	var archived []string
	for _, c := range toArchive {
		if c.ArchivedAt == 0 {
			c.ArchivedAt = nowMS
			if err := r.cfg.Docs.UpdateChatFields(c); err != nil {
				return model.BotDeleteResult{}, err
			}
		}
		archived = append(archived, c.ID)
	}

	if err := r.cfg.Docs.RemoveProject(homeID); err != nil {
		return model.BotDeleteResult{}, err
	}
	return model.BotDeleteResult{
		HomeID:          homeID,
		BotID:           key,
		ArchivedChatIDs: archived,
		UnassignedIDs:   unassigned,
	}, nil
}

// newBotHomeID mints a project id no live row holds, so a storage row never
// shadows a directory.
func (r *BotRuntime) newBotHomeID() (string, error) {
	used := make(map[string]bool)
	for _, project := range r.cfg.Docs.ProjectList() {
		used[project.ID] = true
	}
	for attempt := 0; attempt < 100; attempt++ {
		id := core.NewProjectID()
		if used[id] {
			continue
		}
		if err := core.ValidateBotProjectID(id); err != nil {
			continue
		}
		return id, nil
	}
	return "", errors.New("hostcore: could not mint a unique bot home id")
}
