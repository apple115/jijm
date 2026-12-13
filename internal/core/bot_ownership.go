package core

import (
	"errors"
	"strings"
	"time"
)

// ProjectOwner resolves the implicit primary of existing projects without
// rewriting their chats, memory paths or timers. A home is never a target.
func ProjectOwner(p Project) (homeID, botID string) {
	if p.BotHome {
		return "", ""
	}
	if p.OwnerHomeID == "" && p.OwnerBotID == "" {
		return p.ID, NormalizeChatRef(p.ID)
	}
	return p.OwnerHomeID, NormalizeChatRef(p.OwnerBotID)
}

// BotProjects returns work directories only. Existing local bots remain
// collaborators when someone assigns another owner to their original project.
func BotProjects(projects []Project, homeID, botID string) []Project {
	botID = NormalizeChatRef(botID)
	out := make([]Project, 0)
	for _, p := range projects {
		if p.BotHome || p.ID == "" {
			continue
		}
		home, key := ProjectOwner(p)
		if p.ID == homeID || (home == homeID && key == botID && home != "" && key != "") {
			out = append(out, p)
		}
	}
	return out
}

// A standalone bot has its own storage namespace from day one. Its stable
// key is independent of any directory subsequently assigned to it.
func NewBotHome(name, instructions, model string, now time.Time) (Project, error) {
	b := DefaultBot(NewProjectID(), now)
	if name = strings.Join(strings.Fields(name), " "); name != "" {
		b.Name = name
	}
	b.Instructions = strings.TrimSpace(instructions)
	b.Model = strings.TrimSpace(model)
	if err := b.Validate(); err != nil {
		return Project{}, err
	}
	return Project{ID: b.ProjectID, Name: b.Name, Created: b.Created, BotHome: true, Bots: []Bot{b}}, nil
}

// SetProjectOwner changes just the owner reference on an already loaded row.
// Clearing both fields restores the legacy default. Keys from older releases
// are local to a project, so two distinct records must not share a work key.
func SetProjectOwner(target *Project, home *Project, botID string) error {
	if target.BotHome || target.ID == "" {
		return ErrBotProjectMissing
	}
	botID = NormalizeChatRef(botID)
	if home == nil && botID == "" {
		target.OwnerHomeID, target.OwnerBotID = "", ""
		return nil
	}
	if home == nil || botID == "" {
		return ErrProjectBotMissing
	}
	if _, ok := FindBot(*home, botID); !ok {
		return ErrProjectBotMissing
	}
	if home.ID != target.ID {
		if _, exists := FindBot(*target, botID); exists || botID == NormalizeChatRef(target.ID) {
			return errors.New("Bot ID 与项目中的其他 Bot 冲突")
		}
	}
	target.OwnerHomeID, target.OwnerBotID = home.ID, botID
	return nil
}

// WorkProjects excludes storage namespaces from directory pickers and counts.
func WorkProjects(projects []Project) []Project {
	var out []Project
	for _, p := range projects {
		if !p.BotHome {
			out = append(out, p)
		}
	}
	return out
}
