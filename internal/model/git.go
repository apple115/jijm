package model

type Status struct {
	Branch       string
	Upstream     string
	UpstreamGone bool
	Detached     bool
	NoCommits    bool
	Ahead        int
	Behind       int
	Entries      []Entry
	Changed      int
	Untracked    int
	Truncated    bool
}

type Entry struct {
	X    string `json:"x"`
	Y    string `json:"y"`
	Path string `json:"path"`
	Orig string `json:"orig,omitempty"`

	Fold string `json:"fold,omitempty"`
}

type Diff struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`

	Note string `json:"note,omitempty"`
}

type FileDiff struct {
	Path      string `json:"path"`
	Untracked bool   `json:"untracked,omitempty"`
	Staged    Diff   `json:"staged"`
	Work      Diff   `json:"work"`

	UntrackedEntries []UntrackedEntry `json:"untracked_entries,omitempty"`

	Truncated bool `json:"truncated,omitempty"`

	Folds map[string]string `json:"-"`
}

type UntrackedEntry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
	Diff Diff   `json:"diff"`
}

type Worktree struct {
	Path     string `json:"path"`
	Head     string `json:"head,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Detached bool   `json:"detached,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
	Main     bool   `json:"main,omitempty"`
}

type Branch struct {
	Name     string `json:"name"`
	Current  bool   `json:"current,omitempty"`
	Upstream string `json:"upstream,omitempty"`
}

type Commit struct {
	Hash       string
	Short      string
	Author     string
	Time       int64
	Subject    string
	Email      string
	Parents    string
	Refs       string
	Graph      string
	GraphAfter string
}

type Log struct {
	Commits   []Commit
	Truncated bool
}

const DefaultLogLimit = 20
