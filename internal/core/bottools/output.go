package bottools

import "jijm/internal/core"

// --- project_board ---------------------------------------------------------

// BoardRow is one JSON board line: the jump target, what to call it, the
// deterministic status line and when it last moved.
type BoardRow struct {
	ChatID         string `json:"chat_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	LastActivityMS int64  `json:"last_activity_ms"`
	LastActivity   string `json:"last_activity,omitempty"`
}

// BoardGroup is one heading and its rows, in display order.
type BoardGroup struct {
	Key   string     `json:"key"`
	Title string     `json:"title"`
	Rows  []BoardRow `json:"rows"`
}

// BoardResult is the project_board payload.
type BoardResult struct {
	ProjectID   string                  `json:"project_id"`
	ProjectName string                  `json:"project_name,omitempty"`
	Groups      []BoardGroup            `json:"groups"`
	Rows        int                     `json:"rows"`
	Terminals   []core.BotBoardTerminal `json:"terminals,omitempty"`
}

// --- chat_list -------------------------------------------------------------

type ChatListItem struct {
	ChatID     string `json:"chat_id"`
	Title      string `json:"title"`
	Role       string `json:"role"`
	BotID      string `json:"bot_id,omitempty"`
	Archived   bool   `json:"archived,omitempty"`
	Running    bool   `json:"running"`
	Waiting    bool   `json:"waiting"`
	WaitKind   string `json:"wait_kind,omitempty"`
	Status     string `json:"status"`
	Turns      int    `json:"turns"`
	LastActive string `json:"last_active,omitempty"`
}

type ChatListResult struct {
	ProjectID   string         `json:"project_id"`
	ProjectName string         `json:"project_name,omitempty"`
	Total       int            `json:"total"`
	Offset      int            `json:"offset"`
	Limit       int            `json:"limit"`
	HasMore     bool           `json:"has_more"`
	Chats       []ChatListItem `json:"chats"`
}

// --- chat_read -------------------------------------------------------------

// ChatMessage is one recent message in a chat_read result.
type ChatMessage struct {
	ID              string `json:"id,omitempty"`
	Kind            string `json:"kind"`
	Text            string `json:"text,omitempty"`
	Time            string `json:"time,omitempty"`
	Tool            string `json:"tool,omitempty"`
	ToolDetail      string `json:"tool_detail,omitempty"`
	ToolDone        bool   `json:"tool_done,omitempty"`
	ToolOK          bool   `json:"tool_ok,omitempty"`
	IsError         bool   `json:"is_error,omitempty"`
	PermissionState string `json:"permission_state,omitempty"`
}

// RunState is the current run status of one chat.
type RunState struct {
	ID         string `json:"id"`
	Terminal   string `json:"terminal,omitempty"`
	State      string `json:"state"`
	Status     string `json:"status,omitempty"`
	StatusKind string `json:"status_kind,omitempty"`
	Message    string `json:"message,omitempty"`
	CreatedMS  uint64 `json:"created_ms,omitempty"`
	FinishedMS uint64 `json:"finished_ms,omitempty"`
}

// ChatSummary is the chat header in a chat_read result.
type ChatSummary struct {
	ChatID     string `json:"chat_id"`
	Title      string `json:"title"`
	Role       string `json:"role"`
	ProjectID  string `json:"project_id"`
	Running    bool   `json:"running"`
	Waiting    bool   `json:"waiting"`
	WaitKind   string `json:"wait_kind,omitempty"`
	Status     string `json:"status"`
	LastActive string `json:"last_active,omitempty"`
}

// ChatReadResult is the chat_read payload.
type ChatReadResult struct {
	Chat     ChatSummary   `json:"chat"`
	Messages []ChatMessage `json:"messages"`
	Runs     []RunState    `json:"runs"`
}

// --- chat_new --------------------------------------------------------------

// ChatNewResult says where the new chat went, so the bot can tell the person
// which chat it opened instead of delegating silently.
type ChatNewResult struct {
	ChatID      string `json:"chat_id"`
	Title       string `json:"title"`
	Role        string `json:"role"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	Placement   string `json:"placement"`
}

// --- chat_send -------------------------------------------------------------

// ChatSendResult reports the appended instruction.
type ChatSendResult struct {
	ChatID string `json:"chat_id"`
	Sent   bool   `json:"sent"`
	Queued bool   `json:"queued"`
}

// --- chat_rename -----------------------------------------------------------

// ChatRenameResult reports the new title.
type ChatRenameResult struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title"`
}

// --- chat_archive ----------------------------------------------------------

// ChatArchiveItem is one id's outcome. A refusal is reported here, not as a
// call failure, so a batch can mix successes and refusals.
type ChatArchiveItem struct {
	ChatID   string `json:"chat_id"`
	Title    string `json:"title,omitempty"`
	OK       bool   `json:"ok"`
	Archived bool   `json:"archived"`
	Changed  bool   `json:"changed"`
	Reason   string `json:"reason,omitempty"`
}

// ChatArchiveResult is the chat_archive payload. Archived is the requested
// state; each row carries the state it reached. The tool is idempotent, so a
// repeated call reports OK with changed=false.
type ChatArchiveResult struct {
	Archived  bool              `json:"archived"`
	Succeeded int               `json:"succeeded"`
	Failed    int               `json:"failed"`
	Results   []ChatArchiveItem `json:"results"`
}

// --- chat_interrupt --------------------------------------------------------

// ChatInterruptResult reports what was interrupted.
type ChatInterruptResult struct {
	ChatID      string   `json:"chat_id"`
	Interrupted bool     `json:"interrupted"`
	Runs        []string `json:"runs"`
}

// --- remember --------------------------------------------------------------

// RememberResult reports the entry that was written or folded into an existing
// one.
type RememberResult struct {
	ID         string   `json:"id"`
	Scope      string   `json:"scope"`
	ProjectID  string   `json:"project_id,omitempty"`
	Kind       string   `json:"kind"`
	Body       string   `json:"text"`
	Tags       []string `json:"tags,omitempty"`
	Source     string   `json:"source"`
	Confidence string   `json:"confidence"`
	Created    string   `json:"created"`
	Updated    string   `json:"updated"`
	CreatedNew bool     `json:"created_new"`
}

// --- history_search --------------------------------------------------------

// HistoryHit is one snippet with the citation needed to drill into the
// original turn.
type HistoryHit struct {
	ChatID   string  `json:"chat_id"`
	EntryID  string  `json:"entry_id"`
	Time     string  `json:"time"`
	Role     string  `json:"role,omitempty"`
	Seq      int     `json:"seq"`
	Score    float64 `json:"score"`
	Snippet  string  `json:"snippet"`
	Citation string  `json:"citation"`
}

// HistoryResult is the history_search payload.
type HistoryResult struct {
	Terms  string       `json:"terms"`
	Count  int          `json:"count"`
	Hits   []HistoryHit `json:"hits"`
	ChatID string       `json:"chat_id,omitempty"`
	From   string       `json:"from,omitempty"`
	To     string       `json:"to,omitempty"`
}

// --- memory_search ---------------------------------------------------------

// MemoryHit is one curated memory entry in a search result. Summary is the
// index line; Body is the entry itself.
type MemoryHit struct {
	ID           string   `json:"id"`
	Scope        string   `json:"scope"`
	ProjectID    string   `json:"project_id,omitempty"`
	Kind         string   `json:"kind"`
	Body         string   `json:"text"`
	Summary      string   `json:"summary"`
	Tags         []string `json:"tags,omitempty"`
	Source       string   `json:"source"`
	Confidence   string   `json:"confidence"`
	Created      string   `json:"created"`
	Updated      string   `json:"updated"`
	Active       bool     `json:"active"`
	ValidTo      string   `json:"valid_to,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
}

// MemoryResult is the memory_search payload.
type MemoryResult struct {
	Scope   string      `json:"scope"`
	Query   string      `json:"query"`
	Count   int         `json:"count"`
	Entries []MemoryHit `json:"entries"`
}

// --- goal_update -----------------------------------------------------------

// GoalResult is the goal_update payload.
type GoalResult struct {
	GoalID      string     `json:"goal_id"`
	ProjectID   string     `json:"project_id"`
	Title       string     `json:"title"`
	Status      string     `json:"status"`
	Plan        []GoalStep `json:"plan"`
	Progress    []string   `json:"progress"`
	LinkedChats []string   `json:"linked_chats,omitempty"`
	LinkedRuns  []string   `json:"linked_runs,omitempty"`
	Source      string     `json:"source"`
	Created     string     `json:"created"`
	Updated     string     `json:"updated"`
	CreatedNew  bool       `json:"created_new"`
	NextCheck   string     `json:"next_check,omitempty"`
}

// --- terminal_read ---------------------------------------------------------

type TerminalReadResult struct {
	Terminal  string `json:"terminal"`
	Name      string `json:"name,omitempty"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// --- wait ------------------------------------------------------------------

type WaitResult struct {
	TimerID   string `json:"timer_id"`
	ChatID    string `json:"chat_id"`
	FireAt    string `json:"fire_at"`
	InMinutes int    `json:"in_minutes"`
}
