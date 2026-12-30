package core

import (
	"strings"

	"jijm/internal/model"
)

type Project struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"`

	HostID  string `json:"-"`
	Env     string `json:"env,omitempty"`
	Path    string `json:"path"`
	Created int64  `json:"created"`

	Bots []Bot `json:"bots,omitempty"`

	Bot *Bot `json:"bot,omitempty"`

	BotHome bool `json:"bot_home,omitempty"`

	OwnerHomeID string `json:"owner_home_id,omitempty"`
	OwnerBotID  string `json:"owner_bot_id,omitempty"`
}

func (p Project) Host() string {
	if strings.TrimSpace(p.Machine) == "" {
		return "local"
	}
	return p.Machine
}

func ChatSidecarCwd(cwd string, project *Project, localDeviceID string) string {
	if project == nil || project.Path == "" {
		return cwd
	}
	machine := strings.TrimSpace(project.Machine)
	hostID := strings.TrimSpace(project.HostID)
	if (machine == "" || machine == "local") && (hostID == "" || hostID == strings.TrimSpace(localDeviceID)) {
		return project.Path
	}
	return cwd
}

func ChatWorkspacePath(chat Chat) string {
	if ChatRoleOf(chat) == ChatRoleBot {
		return ""
	}
	if wt := strings.TrimSpace(chat.WorktreePath); wt != "" {
		return model.CleanEnvPath("", wt)
	}
	if repo := strings.TrimSpace(chat.RepoPath); repo != "" {
		return model.CleanEnvPath("", repo)
	}
	return ""
}

func ChatWorkspaceCwd(project *Project, chat Chat) string {
	if project == nil {
		return ""
	}
	base := strings.TrimSpace(project.Path)
	if base == "" {
		return ""
	}
	base = model.CleanEnvPath(project.Env, base)
	ws := strings.TrimSpace(chat.WorktreePath)
	if ChatRoleOf(chat) == ChatRoleBot {
		ws = ""
	} else if ws == "" {
		ws = strings.TrimSpace(chat.RepoPath)
	}
	if ws == "" {
		return base
	}
	ws = model.CleanEnvPath(project.Env, ws)
	if !model.EnvPathWithin(project.Env, base, ws) {
		return base
	}
	return ws
}
