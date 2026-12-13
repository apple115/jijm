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
	// ProjectsDoc is the hc document holding the project list. It is the
	// only copy: the GUI restarting does not lose it (docs/architecture.md
	// 8.3).
	ProjectsDoc = "jijm.projects"
	// ProjectsDocLimit is hc's value limit for one document.
	ProjectsDocLimit = 1 << 20
)

// ProjectsDocValue is the value stored under ProjectsDoc.
type ProjectsDocValue struct {
	Projects []Project `json:"projects"`
}

// ProjectsWireDoc is the document shape DocGet returns and LoadProjects
// decodes: the persisted project fields plus the workspace-owned host
// binding. SaveProjects writes ProjectsDocValue, whose Project has no host_id
// field, so an ordinary projects save can never invent a binding and the
// legacy hc document never gains one.
type ProjectsWireDoc struct {
	Projects []ProjectWire `json:"projects"`
}

// ProjectWire is one project on the read path. The embedded Project keeps
// the persisted shape; HostID is the binding only the workspace document
// owns, so it travels beside the persisted fields rather than inside them.
type ProjectWire struct {
	Project
	HostID string `json:"host_id,omitempty"`
}

// ProjectWireList maps a project projection to the read shape, carrying the
// workspace host binding the persisted project fields never hold.
func ProjectWireList(projects []Project) []ProjectWire {
	out := make([]ProjectWire, len(projects))
	for i, p := range projects {
		out[i] = ProjectWire{Project: p, HostID: p.HostID}
	}
	return out
}

// LoadProjects reads the project list and the version a later SaveProjects
// must carry. A document that does not exist yet is an empty list at
// version 0, not an error. A project without a name takes the last element
// of its path.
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
		// The read migration: a row with only the legacy Bot reads as a
		// one-element Bots list. The stored document is left alone, so the
		// first real write is what moves the row to the new shape.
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

// SaveProjects writes the list with the version LoadProjects returned. A
// version conflict is merged three ways against baseline, the last list
// read from or written to the document: additions from both instances
// survive, a deletion applies only to an entry the other side left alone,
// and a same-id change on both sides resolves to the remote copy. The
// merged list is written back with the version just read, up to
// DocSaveRetries times.
func SaveProjects(ctx context.Context, docs DocStore, projects []Project, version uint64, baseline []Project) (SaveResult[Project], error) {
	// Every write carries the authoritative list only: the legacy alias is
	// synthesized into Bots when needed, then cleared. The returned items
	// are the shape that was written.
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

// ProjectID is the identity a projects merge matches entries by.
func ProjectID(p Project) string { return p.ID }

// BotKey is the identity a bot-list merge matches entries by.
func BotKey(b Bot) string { return b.Key() }

// ProjectsWriteList returns the value a save marshals: the legacy Bot alias is
// cleared, so a write only ever produces the authoritative bots list. A row
// that had only Bot reaches here with Bots already synthesized by the load, so
// the first save is the migration.
func ProjectsWriteList(projects []Project) []Project {
	if projects == nil {
		return nil
	}
	out := make([]Project, len(projects))
	for i, p := range projects {
		// A caller that built the row in memory may still carry only the
		// legacy record; synthesize the list from it so the first write is
		// the one that moves the row to the new shape.
		bots, _ := NormalizeProjectBots(p.ID, p.Bots, p.Bot)
		p.Bots = bots
		p.Bot = nil
		out[i] = p
	}
	return out
}

// CloneProjects deep-copies a project list, keeping nil as nil. Each bot and
// each skill slice is detached, because the three-way merge compares a
// baseline against the live list: a shared backing array would make an edit
// look like it had already happened on both sides. The legacy Bot pointer is
// copied too, though it is only read.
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

// SameProjectFields is the project-row equality the three-way merge uses. The
// bot list is deliberately excluded: it is merged record by record, so a bot
// change does not hide (or cause) a row-level conflict.
func SameProjectFields(a, b Project) bool {
	return sameProjectCore(a, b) && sameProjectOwner(a, b)
}

// sameProjectCore compares everything but the owner pair; the two groups are
// merged independently so a rename never conflicts with a reassignment.
func sameProjectCore(a, b Project) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Machine == b.Machine &&
		a.Path == b.Path && a.Created == b.Created && a.BotHome == b.BotHome
}

func sameProjectOwner(a, b Project) bool {
	return a.OwnerHomeID == b.OwnerHomeID && a.OwnerBotID == b.OwnerBotID
}

// mergeProjectGroups combines a row both sides changed when each field group
// changed on at most one side. It reports false when a group changed
// differently on both sides, which stays an ordinary row conflict.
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

// SameProject is full equality, including the bot list compared by Key and
// fields in any order. SameDocList uses it to decide whether a merged list
// still needs a write.
func SameProject(a, b Project) bool {
	return SameProjectFields(a, b) && SameBotList(a.Bots, b.Bots)
}

// MergeProjects merges the project rows three ways, then merges each row's bot
// list three ways on its own. The second step is what lets one instance create
// a bot while another creates a different bot without either losing: the row
// merge sees unchanged scalar fields, and the list merge keeps both additions.
// A reorder of the list is not a change; a same-bot edit on both sides resolves
// to the remote copy and counts as a conflict.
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
		// Both sides changed the row. Disjoint field groups combine; the
		// bot list is merged separately below from the untouched copies.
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

// ProjectPrompt is appended to the supervisor prompt while a project is
// active. It names the project and makes its cwd, machine and label part
// of every worker the orchestrator starts. The labels say "Project" so they
// cannot be mistaken for the orchestrator's own cwd and machine.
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

// NewProjectID is 8 lowercase hex. It is short enough for a doc name and a
// label value, and never a secret.
func NewProjectID() string { return NewHexID(4) }
