package core

// DefaultChatEngine is the engine a new chat starts on. Stored names are
// engine values (empty is Claude Code), so this is the row's engine field.
// A chat written before engines existed still reads as Claude Code; only
// chats created from now on start here.
const DefaultChatEngine = "pi"

// Chat is one conversation in the tab row. It owns a Claude session id and
// an optional project; messages stay in the sidecar's transcript.
type Chat struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	SessionID string `json:"session_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	// RepoPath is the repository this chat works in, absolute on the chat's
	// host. Empty means no workspace is bound yet; a project root is kept
	// here explicitly when the person chose the root of a multi-repo project.
	RepoPath string `json:"repo_path,omitempty"`
	// WorktreePath is the linked worktree this chat works in, absolute on the
	// chat's host. Empty means the repository's main worktree.
	WorktreePath string `json:"worktree_path,omitempty"`
	Model        string `json:"model,omitempty"`
	Effort       string `json:"effort,omitempty"`
	// Engine names the chat's current engine: empty is Claude Code, the
	// value every row written before engines existed reads as.
	Engine string `json:"engine,omitempty"`
	// Mode is the chat's Claude permission mode. Empty (or a value this
	// build does not know) means dontAsk, the original behavior.
	Mode string `json:"mode,omitempty"`
	// Role says whose chat this is: user, bot or work (docs/project-bot.md 7).
	// A document written before the field existed decodes as empty, which
	// reads as a user chat; no migration is needed or performed.
	Role string `json:"role,omitempty"`
	// BotID is the bot this chat belongs to, set for a bot chat and for a
	// work chat the bot opened. Empty means no bot owns the chat. In v1 one
	// bot serves one project, so the value is the Bot record's ID (its
	// project id).
	BotID string `json:"bot_id,omitempty"`
	// ParentChat is the chat this one was opened from, for a chat the bot
	// created or a side chat. Empty means it has no parent.
	ParentChat string `json:"parent_chat,omitempty"`
	// HostID is the host that executes this chat. Empty means the local
	// device for rows written before chat bindings existed.
	HostID string `json:"host_id,omitempty"`
	// Host is the display name of HostID. It is empty for the local host,
	// which is the default and is not repeated on every chat row.
	Host    string `json:"host,omitempty"`
	Created int64  `json:"created"`
	// Updated is the last time anything a chat list row shows changed,
	// in unix milliseconds. It orders the mobile chat list; documents
	// written before the field existed fall back to Created.
	Updated int64 `json:"updated"`
	// AutoTitle is the legacy eligibility flag of the retired automatic
	// title feature. It is kept only so old documents and other replicas
	// round-trip unchanged; nothing writes or reads it as behavior.
	AutoTitle bool `json:"auto_title,omitempty"`
	// TitleLocked marks a title the person chose on purpose. The automatic
	// topic updater leaves locked rows alone; clear the lock only by choosing
	// a new title, which keeps it locked.
	TitleLocked bool `json:"title_locked,omitempty"`
	// ArchivedAt is when the chat was archived, in unix milliseconds. Zero
	// means visible. Archiving is a reversible hide: the chat, its session
	// and every message stay, and a new turn clears the stamp. It travels in
	// the chat document, so reconnect and restart keep it.
	ArchivedAt int64 `json:"archived_at,omitempty"`
}

// Machine is one sidebar row: the local core or a remote core.
type Machine struct {
	Name    string
	Host    string
	Version string
	State   string // connected / connecting / needs_login / unreachable / unknown
	Local   bool
	Why     string
}

// Run is the GUI's view of a logical task, built from a terminal's
// jijm.* labels (docs/architecture.md 8.2). It holds plain data only.
type Run struct {
	ID          string // 16-hex value of label jijm.run
	Terminal    string // address, such as t7 or box/t7
	Kind        string // claude / codex / pi
	Project     string // 8-hex value of label jijm.project, or ""
	ChatID      string // 8-hex value of label jijm.chat, or ""
	Host        string // "" = this machine
	Name        string // terminal name or title, for display
	Cwd         string
	State       string // live / finished / lost / removed
	Status      string // OSC 7501 state, or unknown when not reported
	StatusKind  string // blocked only: permission / question / auth
	StatusMsg   string // the program's own words
	StatusApp   string
	StatusTitle string
	Progress    *uint8 // 0..100 when the program reports one
	Turn        uint64
	CreatedMS   uint64
	FinishedMS  uint64
}

// Title is what the sidebar calls the run.
func (r Run) Title() string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}
