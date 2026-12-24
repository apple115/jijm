package bottools

type BoardRow struct {
	ChatID         string `json:"chat_id"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	LastActivityMS int64  `json:"last_activity_ms"`
	LastActivity   string `json:"last_activity,omitempty"`
}

type BoardGroup struct {
	Key   string     `json:"key"`
	Title string     `json:"title"`
	Rows  []BoardRow `json:"rows"`
}

type BoardResult struct {
	ProjectID   string       `json:"project_id"`
	ProjectName string       `json:"project_name,omitempty"`
	Groups      []BoardGroup `json:"groups"`
	Rows        int          `json:"rows"`
}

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

type ChatReadResult struct {
	Chat     ChatSummary   `json:"chat"`
	Messages []ChatMessage `json:"messages"`
	Runs     []RunState    `json:"runs"`
}

type ChatNewResult struct {
	ChatID      string `json:"chat_id"`
	Title       string `json:"title"`
	Role        string `json:"role"`
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name,omitempty"`
	Placement   string `json:"placement"`
}

type ChatSendResult struct {
	ChatID string `json:"chat_id"`
	Sent   bool   `json:"sent"`
	Queued bool   `json:"queued"`
}

type ChatRenameResult struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title"`
}

type ChatArchiveItem struct {
	ChatID   string `json:"chat_id"`
	Title    string `json:"title,omitempty"`
	OK       bool   `json:"ok"`
	Archived bool   `json:"archived"`
	Changed  bool   `json:"changed"`
	Reason   string `json:"reason,omitempty"`
}

type ChatArchiveResult struct {
	Archived  bool              `json:"archived"`
	Succeeded int               `json:"succeeded"`
	Failed    int               `json:"failed"`
	Results   []ChatArchiveItem `json:"results"`
}

type ChatInterruptResult struct {
	ChatID      string   `json:"chat_id"`
	Interrupted bool     `json:"interrupted"`
	Runs        []string `json:"runs"`
}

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

type HistoryResult struct {
	Terms  string       `json:"terms"`
	Count  int          `json:"count"`
	Hits   []HistoryHit `json:"hits"`
	ChatID string       `json:"chat_id,omitempty"`
	From   string       `json:"from,omitempty"`
	To     string       `json:"to,omitempty"`
}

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

type MemoryResult struct {
	Scope   string      `json:"scope"`
	Query   string      `json:"query"`
	Count   int         `json:"count"`
	Entries []MemoryHit `json:"entries"`
}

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

type WaitResult struct {
	TimerID   string `json:"timer_id"`
	ChatID    string `json:"chat_id"`
	FireAt    string `json:"fire_at"`
	InMinutes int    `json:"in_minutes"`
}
