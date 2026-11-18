package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

const (
	// ProjectsDoc is the hc document holding the project list. It is the
	// only copy: the GUI restarting does not lose it (docs/architecture.md
	// 8.3).
	ProjectsDoc = "jijm.projects"
	// projectsDocLimit is hc's value limit for one document.
	projectsDocLimit = 1 << 20
	// projectExecTimeout bounds the directory check.
	projectExecTimeout = 10 * time.Second
)

// Project is one directory a person works in, here or on an hc machine.
// Machine empty means this machine; Path is absolute on that machine
// because hc does not expand ~.
type Project struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Machine string `json:"machine,omitempty"`
	// HostID is the jijm host that owns the project, read from the
	// workspace document row. The document is the source of truth for the
	// binding: it travels in the DocGet read shape (projectsWireDoc) and
	// never in the projects document SaveProjects writes, so a settings or
	// projects write cannot invent one.
	HostID  string `json:"-"`
	Path    string `json:"path"`
	Created int64  `json:"created"`
	// Bots is the authoritative bot list: one to sixteen records, primary
	// first after a read. It rides on the project row so a project's bots are
	// stored with the project in the projects document, not in a store of
	// their own; bot_record.go owns the reads and writes. Records are
	// immutable: an update replaces an entry instead of mutating through it.
	Bots []Bot `json:"bots,omitempty"`
	// Bot is the legacy single-bot record, read-only compatibility with a
	// document written before multi-bot. A loader treats it as Bots when Bots
	// is absent; a writer only writes Bots and clears this alias. bot_record.go
	// owns the reads and the migration.
	Bot *Bot `json:"bot,omitempty"`
}

// Host is the machine a project lives on for display: "local" when it is
// this machine.
func (p Project) Host() string {
	if strings.TrimSpace(p.Machine) == "" {
		return "local"
	}
	return p.Machine
}

// projectsDoc is the value stored under ProjectsDoc.
type projectsDoc struct {
	Projects []Project `json:"projects"`
}

// projectsWireDoc is the document shape DocGet returns and LoadProjects
// decodes: the persisted project fields plus the workspace-owned host
// binding. SaveProjects writes projectsDoc, whose Project has no host_id
// field, so an ordinary projects save can never invent a binding and the
// legacy hc document never gains one.
type projectsWireDoc struct {
	Projects []projectWire `json:"projects"`
}

// projectWire is one project on the read path. The embedded Project keeps
// the persisted shape; HostID is the binding only the workspace document
// owns, so it travels beside the persisted fields rather than inside them.
type projectWire struct {
	Project
	HostID string `json:"host_id,omitempty"`
}

// projectWireList maps a project projection to the read shape, carrying the
// workspace host binding the persisted project fields never hold.
func projectWireList(projects []Project) []projectWire {
	out := make([]projectWire, len(projects))
	for i, p := range projects {
		out[i] = projectWire{Project: p, HostID: p.HostID}
	}
	return out
}

// DocStore is the part of *hc.Client project storage needs. It is an
// interface so the round trip and the version conflict can be tested
// without a connection.
type DocStore interface {
	DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error)
	DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error)
}

// LoadProjects reads the project list and the version a later SaveProjects
// must carry. A document that does not exist yet is an empty list at
// version 0, not an error. A project without a name takes the last element
// of its path.
func LoadProjects(ctx context.Context, docs DocStore) ([]Project, uint64, error) {
	raw, version, err := docs.DocGet(ctx, ProjectsDoc)
	if err != nil {
		if isNotFound(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, version, nil
	}
	if len(raw) > projectsDocLimit {
		return nil, version, fmt.Errorf("projects document is %d bytes; limit is %d",
			len(raw), projectsDocLimit)
	}

	var doc projectsWireDoc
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
		bots, diags := normalizeProjectBots(p.ID, p.Bots, p.Bot)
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
// docSaveRetries times.
func SaveProjects(ctx context.Context, docs DocStore, projects []Project, version uint64, baseline []Project) (docSaveResult[Project], error) {
	// Every write carries the authoritative list only: the legacy alias is
	// synthesized into Bots when needed, then cleared. The returned items
	// are the shape that was written.
	local := projectsWriteList(cloneProjects(projects))
	base := projectsWriteList(cloneProjects(baseline))
	conflicts := 0

	for retry := 0; ; retry++ {
		value := projectsDoc{Projects: projectsWriteList(local)}
		raw, err := json.Marshal(value)
		if err != nil {
			return docSaveResult[Project]{Items: local}, err
		}
		if len(raw) > projectsDocLimit {
			return docSaveResult[Project]{Items: local}, fmt.Errorf(
				"projects document is %d bytes; limit is %d",
				len(raw), projectsDocLimit)
		}

		newVersion, err := docs.DocSet(ctx, ProjectsDoc, value, version)
		if err == nil {
			return docSaveResult[Project]{Version: newVersion, Items: local,
				Conflicts: conflicts}, nil
		}
		if !isVersionConflict(err) {
			return docSaveResult[Project]{Items: local}, err
		}
		if retry >= docSaveRetries {
			return docSaveResult[Project]{Items: local, Conflicts: conflicts},
				fmt.Errorf("projects document: %w after %d retries", err, docSaveRetries)
		}

		remote, remoteVersion, readErr := LoadProjects(ctx, docs)
		if readErr != nil {
			return docSaveResult[Project]{Items: local}, readErr
		}
		merged, mergedConflicts := mergeProjects(base, local, remote)
		local = merged
		conflicts += mergedConflicts
		base = projectsWriteList(cloneProjects(remote))
		version = remoteVersion
	}
}

// projectID is the identity a projects merge matches entries by.
func projectID(p Project) string { return p.ID }

// botKey is the identity a bot-list merge matches entries by.
func botKey(b Bot) string { return b.Key() }

// projectsWriteList returns the value a save marshals: the legacy Bot alias is
// cleared, so a write only ever produces the authoritative bots list. A row
// that had only Bot reaches here with Bots already synthesized by the load, so
// the first save is the migration.
func projectsWriteList(projects []Project) []Project {
	if projects == nil {
		return nil
	}
	out := make([]Project, len(projects))
	for i, p := range projects {
		// A caller that built the row in memory may still carry only the
		// legacy record; synthesize the list from it so the first write is
		// the one that moves the row to the new shape.
		bots, _ := normalizeProjectBots(p.ID, p.Bots, p.Bot)
		p.Bots = bots
		p.Bot = nil
		out[i] = p
	}
	return out
}

// cloneProjects deep-copies a project list, keeping nil as nil. Each bot and
// each skill slice is detached, because the three-way merge compares a
// baseline against the live list: a shared backing array would make an edit
// look like it had already happened on both sides. The legacy Bot pointer is
// copied too, though it is only read.
func cloneProjects(projects []Project) []Project {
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

// sameProjectFields is the project-row equality the three-way merge uses. The
// bot list is deliberately excluded: it is merged record by record, so a bot
// change does not hide (or cause) a row-level conflict.
func sameProjectFields(a, b Project) bool {
	return a.ID == b.ID && a.Name == b.Name && a.Machine == b.Machine &&
		a.Path == b.Path && a.Created == b.Created
}

// sameProject is full equality, including the bot list compared by Key and
// fields in any order. sameDocList uses it to decide whether a merged list
// still needs a write.
func sameProject(a, b Project) bool {
	return sameProjectFields(a, b) && sameBotList(a.Bots, b.Bots)
}

// mergeProjects merges the project rows three ways, then merges each row's bot
// list three ways on its own. The second step is what lets one instance create
// a bot while another creates a different bot without either losing: the row
// merge sees unchanged scalar fields, and the list merge keeps both additions.
// A reorder of the list is not a change; a same-bot edit on both sides resolves
// to the remote copy and counts as a conflict.
func mergeProjects(base, local, remote []Project) ([]Project, int) {
	merged, conflicts := mergeDocList(base, local, remote, projectID, sameProjectFields)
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
		bots, botConflicts := mergeDocList(b.Bots, l.Bots, r.Bots, botKey, sameBot)
		merged[i].Bots = bots
		conflicts += botConflicts
	}
	return merged, conflicts
}

// isVersionConflict recognizes the hc rejection of a write to a document
// whose version moved. The message is matched because hc's error code for
// a stale version is not part of the schema this client relies on.
func isVersionConflict(err error) bool {
	var rpc *hc.RPCError
	if !errors.As(err, &rpc) {
		return false
	}
	msg := strings.ToLower(rpc.Message)
	for _, word := range []string{"conflict", "version", "stale", "mismatch", "precondition"} {
		if strings.Contains(msg, word) {
			return true
		}
	}
	return false
}

// ValidateProject checks that Path is an absolute directory on the
// project's machine. hc's machine.exec runs test -d there, so the answer
// comes from the machine that will run the workers, not from this one.
func ValidateProject(ctx context.Context, exec execCaller, p Project) error {
	path := strings.TrimSpace(p.Path)
	if path == "" {
		return fmt.Errorf("path is empty")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("path %q is not absolute", path)
	}
	result, err := exec.Exec(ctx, hc.ExecSpec{
		On:      p.Machine,
		Argv:    []string{"test", "-d", path},
		Timeout: projectExecTimeout,
	})
	if err != nil {
		return fmt.Errorf("check path: %w", err)
	}
	if result.TimedOut {
		return fmt.Errorf("check path: timed out")
	}
	if result.Code == nil {
		return fmt.Errorf("check path: ended without an exit code")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return fmt.Errorf("path %q is not a directory: %s", path, msg)
		}
		return fmt.Errorf("path %q is not a directory", path)
	}
	return nil
}

// MatchRun reports whether a run belongs to a project. A matching
// jijm.project label is enough. Otherwise the run must be on the same
// machine and its cwd must be inside the project path; the path is
// compared on a separator boundary, so /a/b does not claim /a/bc.
func MatchRun(p Project, r Run) bool {
	if p.ID != "" && strings.TrimSpace(r.Project) == p.ID {
		return true
	}
	if r.Host != p.Machine {
		return false
	}
	return pathWithin(p.Path, r.Cwd)
}

// pathWithin reports whether child is root or below it. Both paths are
// absolute paths on the target machine.
func pathWithin(root, child string) bool {
	return host.PathWithin(root, child)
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

// newProjectID is 8 lowercase hex. It is short enough for a doc name and a
// label value, and never a secret.
func newProjectID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}
