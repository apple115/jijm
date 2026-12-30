package model

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
)

const HostAPIVersion = 14

const HostChatTerminalsAPIVersion = 13

const HostSchedulesAPIVersion = 12

const HostGitExtrasAPIVersion = 11

const HostGitWatchAPIVersion = 14

const HostGitHubSearchAPIVersion = 11

const HostReadAPIVersion = 3

const HostWriteAPIVersion = 4

const HostChatCommandsAPIVersion = 5

const HostTunnelAPIVersion = 6

const HostChatRestartAPIVersion = 7

const HostFilesSearchAPIVersion = 7

const HostChatBtwAPIVersion = 8

const HostPreviewProxyAPIVersion = 10

const (
	DomainGit uint32 = 1 << iota
	DomainFiles
	DomainGitHub
	DomainTerminal
	DomainSchedules

	DomainsAll = DomainGit | DomainFiles | DomainGitHub | DomainTerminal
)

var (
	ErrUnknownProject = errors.New("host: unknown project")

	ErrNotReady = errors.New("host: not ready")

	ErrGitRepoInvalid = errors.New("host: invalid git repository")

	ErrGitPathInvalid = errors.New("host: invalid git path")

	ErrGitWatchUnavailable = errors.New("host: git watch unavailable")

	ErrFileInvalid = errors.New("host: invalid file request")

	ErrFileNotRegular = errors.New("host: file is not regular")
	ErrOutdated       = errors.New("host: interface too old")
)

const WireCodeFileNotRegular = "file_not_regular"

type Caps struct {
	Version     int    `json:"version"`
	Domains     uint32 `json:"domains"`
	ChatRestart *bool  `json:"chat_restart,omitempty"`
}

func (c Caps) Outdated() bool { return c.Version < HostReadAPIVersion }

func (c Caps) HasWrites() bool { return c.Version >= HostWriteAPIVersion }

func (c Caps) HasGitExtras() bool { return c.Version >= HostGitExtrasAPIVersion }

func (c Caps) HasGitWatch() bool { return c.Version >= HostGitWatchAPIVersion }

func (c Caps) HasGitHubSearch() bool { return c.Version >= HostGitHubSearchAPIVersion }

func (c Caps) HasTunnel() bool { return c.Version >= HostTunnelAPIVersion }

func (c Caps) HasChatRestart() bool {
	return c.Version >= HostChatRestartAPIVersion && (c.ChatRestart == nil || *c.ChatRestart)
}

func (c Caps) HasFilesSearch() bool { return c.Version >= HostFilesSearchAPIVersion }

func (c Caps) HasChatBtw() bool { return c.Version >= HostChatBtwAPIVersion }

func (c Caps) HasChatTerminals() bool { return c.Version >= HostChatTerminalsAPIVersion }

func (c Caps) HasSchedules() bool {
	return c.Version >= HostSchedulesAPIVersion && c.Domains&DomainSchedules != 0
}

func (c Caps) HasPreviewProxy() bool { return c.Version >= HostPreviewProxyAPIVersion }

func (c Caps) Has(domain uint32) bool { return c.Domains == 0 || c.Domains&domain != 0 }

type HostGitChange struct {
	Tree   string
	Refs   bool
	Rescan bool
	Error  string
}

type GitCommitSummary struct {
	Hash    string `json:"hash"`
	Short   string `json:"short"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Email   string `json:"email,omitempty"`
	Parents string `json:"parents,omitempty"`
	Refs    string `json:"refs,omitempty"`
	TimeMS  int64  `json:"time_ms"`
}

type HostStash struct {
	Ref     string `json:"ref"`
	Message string `json:"message"`
	TimeMS  int64  `json:"time_ms"`
}

type StashesResult struct {
	Stashes []HostStash `json:"stashes"`
}

type HostLogQuery struct {
	Text   string `json:"text,omitempty"`
	Author string `json:"author,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type LogSearchResult struct {
	Commits []GitCommitSummary `json:"commits"`
}

type StatusResult struct {
	ProjectID    string `json:"project_id"`
	Branch       string `json:"branch"`
	Upstream     string `json:"upstream,omitempty"`
	UpstreamGone bool   `json:"upstream_gone,omitempty"`
	Detached     bool   `json:"detached,omitempty"`
	NoCommits    bool   `json:"no_commits,omitempty"`
	Ahead        int    `json:"ahead"`
	Behind       int    `json:"behind"`
	Changed      int    `json:"changed"`
	Untracked    int    `json:"untracked"`
	Truncated    bool   `json:"truncated,omitempty"`

	LogTruncated bool               `json:"log_truncated,omitempty"`
	Entries      []Entry            `json:"entries"`
	Stat         Diff               `json:"stat"`
	Log          []GitCommitSummary `json:"log"`
	Error        string             `json:"error,omitempty"`
}

type FileDiffResult struct {
	Path             string           `json:"path"`
	Untracked        bool             `json:"untracked,omitempty"`
	Staged           Diff             `json:"staged"`
	Work             Diff             `json:"work"`
	UntrackedEntries []UntrackedEntry `json:"untracked_entries,omitempty"`

	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

type DiffResult struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	Note      string `json:"note,omitempty"`
	Error     string `json:"error,omitempty"`
}

type GitFullTextSection struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

type GitFullTextRequest struct {
	Commit   string               `json:"commit,omitempty"`
	Sections []GitFullTextSection `json:"sections"`
}

type GitSectionFullText struct {
	Label   string `json:"label"`
	Path    string `json:"path"`
	OldText string `json:"old_text,omitempty"`
	NewText string `json:"new_text,omitempty"`
}

type GitFullTextResult struct {
	Sections []GitSectionFullText `json:"sections"`
}

type CommitResult struct {
	ProjectID string `json:"project_id"`
	Hash      string `json:"hash"`
	Patch     Diff   `json:"patch"`
	Error     string `json:"error,omitempty"`
}

type ReposResult struct {
	ProjectID string   `json:"project_id"`
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Limited   bool     `json:"limited,omitempty"`
	Error     string   `json:"error,omitempty"`
}

type WorktreesResult struct {
	ProjectID string     `json:"project_id"`
	Worktrees []Worktree `json:"worktrees"`
	Error     string     `json:"error,omitempty"`
}

type BranchesResult struct {
	ProjectID string   `json:"project_id"`
	Branches  []Branch `json:"branches"`
	Error     string   `json:"error,omitempty"`
}

type FilesSaveResult struct {
	Revision string `json:"revision"`
}

type FilesListResult struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

type DirEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size,omitempty"`
}

type DirListResult struct {
	Path    string     `json:"path"`
	Entries []DirEntry `json:"entries"`
}

type FilesReadResult struct {
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	Binary         bool   `json:"binary"`
	Truncated      bool   `json:"truncated"`
	Text           string `json:"text"`
	Revision       string `json:"revision,omitempty"`
	ImageMediaType string `json:"image_media_type,omitempty"`
	ImageData      []byte `json:"image_data,omitempty"`
	Image          bool   `json:"-"`
	Data           []byte `json:"-"`
	ImageErr       string `json:"-"`
}

type FilesSearchResult struct {
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated,omitempty"`
}

type ChatTerminalInfo struct {
	Address   string `json:"address"`
	ChatID    string `json:"chat_id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Cwd       string `json:"cwd,omitempty"`
	StartedAt int64  `json:"started_at,omitempty"`
}

type CreateChatTerminalReq struct {
	ProjectID string `json:"project_id,omitempty"`

	Cwd string `json:"cwd,omitempty"`
}

type HostPullRequestQuery struct {
	Scope string `json:"scope,omitempty"`
	State string `json:"state,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

type HostGitHubReview struct {
	Author string `json:"author"`
	State  string `json:"state"`
	Body   string `json:"body,omitempty"`
	AtMS   int64  `json:"at_ms,omitempty"`
}

type HostGitHubComment struct {
	Author string `json:"author"`
	Body   string `json:"body"`
	AtMS   int64  `json:"at_ms,omitempty"`
}

type HostGitHubActivity struct {
	PR       GitHubPullRequest   `json:"pr"`
	Checks   []Check             `json:"checks,omitempty"`
	Reviews  []HostGitHubReview  `json:"reviews,omitempty"`
	Comments []HostGitHubComment `json:"comments,omitempty"`
}

type GitHubPullRequestsResult struct {
	PRs []GitHubPullRequest `json:"prs,omitempty"`
}

type GitHubChecksResult struct {
	Checks []Check `json:"checks,omitempty"`
}

type GitHubPRCommitResult struct {
	PR *GitHubPullRequest `json:"pr,omitempty"`
}

type GitHubError struct {
	Code    string
	Message string
}

func (e *GitHubError) Error() string {
	if e == nil {
		return "github: error"
	}
	if e.Message == "" {
		return "github: " + e.Code
	}
	return e.Message
}

func (e *GitHubError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

type GitHubRepo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Remote    string `json:"remote,omitempty"`
	HasRemote bool   `json:"has_remote,omitempty"`
	Branch    string `json:"branch,omitempty"`
}

type GitHubPullRequest struct {
	Number          int     `json:"number"`
	Title           string  `json:"title"`
	State           string  `json:"state"`
	IsDraft         bool    `json:"is_draft,omitempty"`
	Author          string  `json:"author,omitempty"`
	URL             string  `json:"url,omitempty"`
	HeadRefName     string  `json:"head_ref_name,omitempty"`
	BaseRefName     string  `json:"base_ref_name,omitempty"`
	UpdatedAtMS     int64   `json:"updated_at_ms,omitempty"`
	ReviewDecision  string  `json:"review_decision,omitempty"`
	ReviewRequested bool    `json:"review_requested,omitempty"`
	Checks          []Check `json:"checks,omitempty"`
}

type GitHubRun struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	DisplayTitle string `json:"display_title,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Status       string `json:"status,omitempty"`
	Conclusion   string `json:"conclusion,omitempty"`
	Event        string `json:"event,omitempty"`
	CreatedAtMS  int64  `json:"created_at_ms,omitempty"`
	URL          string `json:"url,omitempty"`
}

type GitHubIssue struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	URL         string   `json:"url,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	Comments    int      `json:"comments"`
	UpdatedAtMS int64    `json:"updated_at_ms,omitempty"`
}

type GitHubSnapshotResult struct {
	ProjectID    string             `json:"project_id"`
	Repo         GitHubRepo         `json:"repo"`
	Login        string             `json:"login,omitempty"`
	PR           *GitHubPullRequest `json:"pr,omitempty"`
	Checks       []Check            `json:"checks,omitempty"`
	Runs         []GitHubRun        `json:"runs,omitempty"`
	Issues       []GitHubIssue      `json:"issues,omitempty"`
	BranchPushed bool               `json:"branch_pushed,omitempty"`
	PushChecked  bool               `json:"push_checked,omitempty"`
	PRErr        string             `json:"pr_error,omitempty"`
	ChecksErr    string             `json:"checks_error,omitempty"`
	RunsErr      string             `json:"runs_error,omitempty"`
	IssuesErr    string             `json:"issues_error,omitempty"`
	PushErr      string             `json:"push_error,omitempty"`
	ErrCode      string             `json:"error_code,omitempty"`
	Error        string             `json:"error,omitempty"`
}

type ScheduleRequest struct {
	ProjectID string `json:"project_id"`
	Task      Task   `json:"task,omitempty"`
	Text      string `json:"text,omitempty"`
}

type ScheduleResponse struct {
	Tasks []Task      `json:"tasks,omitempty"`
	Draft Draft       `json:"draft,omitempty"`
	Times []time.Time `json:"times,omitempty"`
}

type TerminalAttachResult struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

const (
	WriteStage = "stage"

	WriteUnstage = "unstage"

	WriteStageAll = "stage_all"

	WriteUnstageAll = "unstage_all"

	WriteCommit = "commit"

	WriteStash = "stash"

	WriteDiscard = "discard"

	WriteSwitchBranch = "switch_branch"

	WriteCreateBranch = "create_branch"

	WriteDeleteBranch = "delete_branch"

	WriteAddWorktree = "add_worktree"

	WriteRemoveWorktree = "remove_worktree"

	WriteFetch = "fetch"

	WritePull = "pull"

	WritePush = "push"

	WriteStashApply = "stash_apply"

	WriteStashPop = "stash_pop"

	WriteStashDrop = "stash_drop"

	WriteCherryPick = "cherry_pick"

	WriteCherryPickAbort = "cherry_pick_abort"
)

type WriteOp struct {
	Kind     string `json:"kind"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message,omitempty"`
	Name     string `json:"name,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Create   bool   `json:"create,omitempty"`
	Force    bool   `json:"force,omitempty"`

	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
}

type WriteResult struct {
	Error string `json:"error,omitempty"`
}

const FilesTimeout = 20 * time.Second

const GitHubLoadTimeout = 90 * time.Second

const FilesSearchDefaultLimit = 40

const FilesSearchTimeout = 5 * time.Second

const MaxTerminalRawBytes = 4 << 10

func ValidDirListPath(raw string) bool {
	if strings.IndexByte(raw, 0) >= 0 {
		return false
	}
	return raw == "" || IsPOSIXAbs(raw) || IsWindowsAbs(raw) || filepath.IsAbs(raw)
}

var ErrUnknownChat = errors.New("host: unknown chat")

var ErrChatTerminalLimit = errors.New("host: chat terminal limit reached")
