// Package model holds the plain display models shared by infrastructure
// adapters, Core, and the UI shell. It owns no I/O and imports nothing from
// jijm.
package model

// Status is the result of git status --porcelain=v1 -b.
type Status struct {
	Branch       string
	Upstream     string
	UpstreamGone bool // the configured upstream branch was deleted
	Detached     bool
	NoCommits    bool // an unborn branch
	Ahead        int
	Behind       int
	Entries      []Entry
	Changed      int // tracked modifications, including renames
	Untracked    int
	Truncated    bool // the runner cut the output
}

// Entry is one porcelain v1 line.
type Entry struct {
	X    string `json:"x"` // index status, one character
	Y    string `json:"y"` // working-tree status, one character
	Path string `json:"path"`
	Orig string `json:"orig,omitempty"` // previous path for a rename or copy, otherwise empty
	// Fold names the .gitattributes reason a diff panel keeps this path's
	// patch folded: "vendored", "generated" or "binary". Empty shows it.
	Fold string `json:"fold,omitempty"`
}

// Diff is a unified diff or a diff --stat summary.
type Diff struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"` // cut by the runner or by this package's output limit
	// Note explains an empty Text that still has something to say, as an
	// untracked directory git cannot diff.
	Note string `json:"note,omitempty"`
}

// FileDiff is one status entry's unified diff, split by where the change
// is. Staged holds what git diff --cached prints, Work what the working
// tree has on top of it. An untracked file has no index part: Staged
// holds git diff --no-index /dev/null output and Untracked is true. An
// untracked directory, which git cannot diff, fills Staged.Note instead.
// Empty texts mean that part has no change.
type FileDiff struct {
	Path      string `json:"path"`
	Untracked bool   `json:"untracked,omitempty"`
	Staged    Diff   `json:"staged"`
	Work      Diff   `json:"work"`
	// UntrackedEntries are the untracked paths a whole-working-tree read
	// found, in status order. A whole-tree read has no Path of its own, so
	// each entry's patch lives here rather than in Staged or Work.
	UntrackedEntries []UntrackedEntry `json:"untracked_entries,omitempty"`
	// Truncated says a transport or caller cut the whole result, not one
	// section's text. A panel shows a quiet "not every change is shown" note.
	Truncated bool `json:"truncated,omitempty"`
	// Folds maps a changed path to the attribute that keeps its patch
	// folded. It is display metadata for the panel: the host marks the
	// status entries, and the whole-tree read joins the two by path here
	// rather than sending the marks twice.
	Folds map[string]string `json:"-"`
}

// UntrackedEntry is one untracked path of a whole-working-tree read. A
// directory has no patch: Dir is true and Diff.Note says why.
type UntrackedEntry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
	Diff Diff   `json:"diff"`
}

// Worktree is one entry of git worktree list --porcelain. Main marks the
// first one, which is the worktree a clone starts with.
type Worktree struct {
	Path     string `json:"path"`
	Head     string `json:"head,omitempty"`
	Branch   string `json:"branch,omitempty"` // the checked-out branch, without refs/heads/
	Detached bool   `json:"detached,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
	Main     bool   `json:"main,omitempty"`
}

// Branch is one local branch of git branch --format. Current marks the
// branch HEAD is on; Upstream is its short upstream name, empty when the
// branch tracks nothing.
type Branch struct {
	Name     string `json:"name"`
	Current  bool   `json:"current,omitempty"`
	Upstream string `json:"upstream,omitempty"`
}

// Commit is one line of the custom git log format.
type Commit struct {
	Hash       string
	Short      string
	Author     string
	Time       int64 // author time, Unix seconds
	Subject    string
	Email      string // raw author email from %ae, not a hosting-service identity
	Parents    string // space-separated full parent hashes from %P
	Refs       string
	Graph      string // git's graph prefix for this commit
	GraphAfter string // git's connecting lines before the next commit
}

// Log is a page of history, newest first.
type Log struct {
	Commits   []Commit
	Truncated bool // the runner cut the output
}

// DefaultLogLimit is used when Log is called with n <= 0.
const DefaultLogLimit = 20
