package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/hc"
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
	// Bot is the project's bot record (bot-count=one in v1). It rides on the
	// project row so the bot is stored with its project in the projects
	// document, not in a store of its own; bot_record.go owns the reads and
	// writes. The record is treated as immutable: an update replaces the
	// pointer instead of mutating through it, so comparisons and the
	// three-way merge keep working on a copied project list.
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
	local := cloneProjects(projects)
	base := cloneProjects(baseline)
	conflicts := 0

	for retry := 0; ; retry++ {
		value := projectsDoc{Projects: local}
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
		merged, mergedConflicts := mergeDocList(base, local, remote, projectID)
		local = merged
		conflicts += mergedConflicts
		base = cloneProjects(remote)
		version = remoteVersion
	}
}

// projectID is the identity a projects merge matches entries by.
func projectID(p Project) string { return p.ID }

// cloneProjects copies a project list, keeping nil as nil.
func cloneProjects(projects []Project) []Project {
	if projects == nil {
		return nil
	}
	return append([]Project(nil), projects...)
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
	if root == "" || child == "" {
		return false
	}
	root = filepath.Clean(root)
	child = filepath.Clean(child)
	if root == child {
		return true
	}
	if root == string(filepath.Separator) {
		return strings.HasPrefix(child, root)
	}
	return strings.HasPrefix(child, root+string(filepath.Separator))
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
