package core

const DefaultChatEngine = "pi"

type Chat struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	SessionID string `json:"session_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`

	RepoPath string `json:"repo_path,omitempty"`

	WorktreePath string `json:"worktree_path,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`

	Engine string `json:"engine,omitempty"`

	Mode string `json:"mode,omitempty"`

	Role string `json:"role,omitempty"`

	BotID string `json:"bot_id,omitempty"`

	ParentChat string `json:"parent_chat,omitempty"`

	HostID string `json:"host_id,omitempty"`

	Host    string `json:"host,omitempty"`
	Created int64  `json:"created"`

	Updated int64 `json:"updated"`

	AutoTitle bool `json:"auto_title,omitempty"`

	TitleLocked bool `json:"title_locked,omitempty"`

	ArchivedAt int64 `json:"archived_at,omitempty"`
}

type Machine struct {
	Name    string
	Host    string
	Version string
	State   string
	Local   bool
	Why     string
}

type Run struct {
	ID          string
	Terminal    string
	Kind        string
	Project     string
	ChatID      string
	Host        string
	Name        string
	Cwd         string
	State       string
	Status      string
	StatusKind  string
	StatusMsg   string
	StatusApp   string
	StatusTitle string
	Progress    *uint8
	Turn        uint64
	CreatedMS   uint64
	FinishedMS  uint64
}

func (r Run) Title() string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}
