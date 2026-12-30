package core

import (
	"context"
	"log"
	"strings"

	"jijm/internal/model"
)

const ProjectsDoc = "jijm.projects"

type ProjectWire struct {
	Project
	HostID string `json:"host_id,omitempty"`
}

func ProjectWireList(projects []Project) []ProjectWire {
	out := make([]ProjectWire, len(projects))
	for i, p := range projects {
		out[i] = ProjectWire{Project: p, HostID: p.HostID}
	}
	return out
}

func NormalizeProjects(in []Project) []Project {
	if len(in) == 0 {
		return nil
	}
	projects := make([]Project, 0, len(in))
	for _, p := range in {
		p.HostID = strings.TrimSpace(p.HostID)
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.Machine = strings.TrimSpace(p.Machine)
		p.Env = strings.TrimSpace(p.Env)
		p.Path = strings.TrimSpace(p.Path)
		if p.Name == "" && p.Path != "" {
			p.Name = model.BaseEnvPath(p.Env, p.Path)
		}
		bots, diags := NormalizeProjectBots(p.ID, p.Bots, p.Bot)
		for _, diag := range diags {
			log.Printf("jijm projects: %s", diag)
		}
		p.Bots = bots
		if p.Bot != nil {
			legacy := p.Bot.Clone()
			p.Bot = &legacy
		}
		projects = append(projects, p)
	}
	return projects
}

func LoadProjects(ctx context.Context, docs DocStore) ([]Project, error) {
	projects, err := docs.LoadProjects(ctx)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(projects) == 0 {
		return nil, nil
	}
	return NormalizeProjects(projects), nil
}

func ProjectsWriteList(projects []Project) []Project {
	if projects == nil {
		return nil
	}
	out := make([]Project, len(projects))
	for i, p := range projects {
		bots, _ := NormalizeProjectBots(p.ID, p.Bots, p.Bot)
		p.Bots = bots
		p.Bot = nil
		out[i] = p
	}
	return out
}

func CloneProjects(projects []Project) []Project {
	if projects == nil {
		return nil
	}
	out := make([]Project, len(projects))
	for i, p := range projects {
		out[i] = p
		if p.Bots != nil {
			bots := make([]Bot, len(p.Bots))
			for j, bot := range p.Bots {
				bots[j] = bot.Clone()
			}
			out[i].Bots = bots
		}
		if p.Bot != nil {
			legacy := p.Bot.Clone()
			out[i].Bot = &legacy
		}
	}
	return out
}

func SameProjectFields(a, b Project) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Machine == b.Machine &&
		a.Env == b.Env && a.Path == b.Path && a.Created == b.Created &&
		a.BotHome == b.BotHome && a.OwnerHomeID == b.OwnerHomeID && a.OwnerBotID == b.OwnerBotID
}

func ProjectPrompt(p Project) string {
	if strings.TrimSpace(p.ID) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nActive project: ")
	b.WriteString(p.Name)
	b.WriteString("\nProject machine: ")
	b.WriteString(p.Host())
	b.WriteString("\nProject cwd: ")
	b.WriteString(p.Path)
	b.WriteString("\nEvery worker you start belongs to this project:\n")
	b.WriteString("- pass --cwd ")
	b.WriteString(p.Path)
	b.WriteString("\n")
	if p.Machine != "" {
		b.WriteString("- add --on ")
		b.WriteString(p.Machine)
		b.WriteString("\n")
	}
	b.WriteString("- add --label jijm.project=")
	b.WriteString(p.ID)
	b.WriteString("\n- find them with hc ls --label jijm.project=")
	b.WriteString(p.ID)
	b.WriteString("\n")
	b.WriteString("- keep the worker inside the project cwd; never leave it\n")
	return b.String()
}

func NewProjectID() string { return NewHexID(4) }
