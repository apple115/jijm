package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"
)

const (
	ProjectsDoc = "jijm.projects"

	ProjectsDocLimit = 1 << 20
)

type ProjectsDocValue struct {
	Projects []Project `json:"projects"`
}

type ProjectsWireDoc struct {
	Projects []ProjectWire `json:"projects"`
}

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

func LoadProjects(ctx context.Context, docs DocStore) ([]Project, uint64, error) {
	raw, version, err := docs.DocGet(ctx, ProjectsDoc)
	if err != nil {
		if IsNotFound(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, version, nil
	}
	if len(raw) > ProjectsDocLimit {
		return nil, version, fmt.Errorf("projects document is %d bytes; limit is %d",
			len(raw), ProjectsDocLimit)
	}

	var doc ProjectsWireDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, version, fmt.Errorf("decode projects: %w", err)
	}
	var projects []Project
	for _, wire := range doc.Projects {
		p := wire.Project
		p.HostID = strings.TrimSpace(wire.HostID)
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.Machine = strings.TrimSpace(p.Machine)
		p.Path = strings.TrimSpace(p.Path)
		if p.Name == "" && p.Path != "" {
			p.Name = filepath.Base(p.Path)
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
	return projects, version, nil
}

func SaveProjects(ctx context.Context, docs DocStore, projects []Project, version uint64, baseline []Project) (SaveResult[Project], error) {

	local := ProjectsWriteList(CloneProjects(projects))
	base := ProjectsWriteList(CloneProjects(baseline))
	conflicts := 0

	for retry := 0; ; retry++ {
		value := ProjectsDocValue{Projects: ProjectsWriteList(local)}
		raw, err := json.Marshal(value)
		if err != nil {
			return SaveResult[Project]{Items: local}, err
		}
		if len(raw) > ProjectsDocLimit {
			return SaveResult[Project]{Items: local}, fmt.Errorf(
				"projects document is %d bytes; limit is %d",
				len(raw), ProjectsDocLimit)
		}

		newVersion, err := docs.DocSet(ctx, ProjectsDoc, value, version)
		if err == nil {
			return SaveResult[Project]{Version: newVersion, Items: local,
				Conflicts: conflicts}, nil
		}
		if !IsVersionConflict(err) {
			return SaveResult[Project]{Items: local}, err
		}
		if retry >= DocSaveRetries {
			return SaveResult[Project]{Items: local, Conflicts: conflicts},
				fmt.Errorf("projects document: %w after %d retries", err, DocSaveRetries)
		}

		remote, remoteVersion, readErr := LoadProjects(ctx, docs)
		if readErr != nil {
			return SaveResult[Project]{Items: local}, readErr
		}
		merged, mergedConflicts := MergeProjects(base, local, remote)
		local = merged
		conflicts += mergedConflicts
		base = ProjectsWriteList(CloneProjects(remote))
		version = remoteVersion
	}
}

func ProjectID(p Project) string { return p.ID }

func BotKey(b Bot) string { return b.Key() }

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
	return sameProjectCore(a, b) && sameProjectOwner(a, b)
}

func sameProjectCore(a, b Project) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Machine == b.Machine &&
		a.Path == b.Path && a.Created == b.Created && a.BotHome == b.BotHome
}

func sameProjectOwner(a, b Project) bool {
	return a.OwnerHomeID == b.OwnerHomeID && a.OwnerBotID == b.OwnerBotID
}

func mergeProjectGroups(base, local, remote Project) (Project, bool) {
	pick := func(same func(a, b Project) bool) (fromLocal, ok bool) {
		switch {
		case same(local, remote), same(remote, base):
			return true, true
		case same(local, base):
			return false, true
		}
		return false, false
	}
	core, okCore := pick(sameProjectCore)
	owner, okOwner := pick(sameProjectOwner)
	if !okCore || !okOwner {
		return Project{}, false
	}
	out := local
	if !core {
		out = remote
	}
	if owner {
		out.OwnerHomeID, out.OwnerBotID = local.OwnerHomeID, local.OwnerBotID
	} else {
		out.OwnerHomeID, out.OwnerBotID = remote.OwnerHomeID, remote.OwnerBotID
	}
	return out, true
}

func SameProject(a, b Project) bool {
	return SameProjectFields(a, b) && SameBotList(a.Bots, b.Bots)
}

func MergeProjects(base, local, remote []Project) ([]Project, int) {
	remote = CloneProjects(remote)
	local = CloneProjects(local)
	baseByIDEarly := make(map[string]Project, len(base))
	for _, p := range base {
		baseByIDEarly[p.ID] = p
	}
	remoteIdx := make(map[string]int, len(remote))
	for i, p := range remote {
		remoteIdx[p.ID] = i
	}
	for i, l := range local {
		b, inBase := baseByIDEarly[l.ID]
		j, inRemote := remoteIdx[l.ID]
		if !inBase || !inRemote {
			continue
		}
		r := remote[j]
		if SameProjectFields(l, b) || SameProjectFields(r, b) || SameProjectFields(l, r) {
			continue
		}

		if combined, ok := mergeProjectGroups(b, l, r); ok {
			local[i], remote[j] = combined, combined
			local[i].Bots, remote[j].Bots = l.Bots, r.Bots
		}
	}
	merged, conflicts := MergeDocList(base, local, remote, ProjectID, SameProjectFields)
	if len(merged) == 0 {
		return merged, conflicts
	}
	byID := func(list []Project) map[string]Project {
		out := make(map[string]Project, len(list))
		for _, p := range list {
			out[p.ID] = p
		}
		return out
	}
	baseByID, localByID, remoteByID := byID(base), byID(local), byID(remote)
	for i := range merged {
		id := merged[i].ID
		b, inBase := baseByID[id]
		l, inLocal := localByID[id]
		r, inRemote := remoteByID[id]
		if !inBase || !inLocal || !inRemote {
			continue
		}
		bots, botConflicts := MergeDocList(b.Bots, l.Bots, r.Bots, BotKey, SameBot)
		merged[i].Bots = bots
		conflicts += botConflicts
	}
	return merged, conflicts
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
