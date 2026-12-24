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

// HostGitExtrasAPIVersion is the version that added stash listing,
// full-history search and the stash/cherry-pick write kinds.
const HostGitExtrasAPIVersion = 11

// HostGitWatchAPIVersion is the version that added the host-side Git file
// watcher (git.watch / git.unwatch and the pushed git.changed event).
const HostGitWatchAPIVersion = 14

// HostGitHubSearchAPIVersion is the version that added repo-level PR
// search, checks, commit→PR and activity reads.
const HostGitHubSearchAPIVersion = 11

// HostReadAPIVersion is the oldest host interface this client can read. A
// host below it is told once to upgrade instead of being probed feature by
// feature. A host at or above it but below HostAPIVersion still serves every
// read; the write RPCs it lacks leave its panels read-only.
const HostReadAPIVersion = 3

// HostWriteAPIVersion is the version that added the write RPCs, git.write and
// files.save. A host at or above it reports CanWrite true on both domains.
const HostWriteAPIVersion = 4

// HostChatCommandsAPIVersion is the version that added chat.commands and its
// pushed chat.commands event. A client talking to an older host shows one
// accurate upgrade message instead of calling a method it cannot serve; a
// host at or above it answers discovery and pushes refreshes.
const HostChatCommandsAPIVersion = 5

const HostTunnelAPIVersion = 6

const HostChatRestartAPIVersion = 7

const HostFilesSearchAPIVersion = 7

// HostChatBtwAPIVersion is the version that added ephemeral /btw side-query
// RPCs (chat.btw.send, chat.btw.interrupt, chat.btw.close) and the pushed
// chat.btw event.
const HostChatBtwAPIVersion = 8

// HostPreviewProxyAPIVersion is the version that added the preview.open RPC
// serving a host-side Tailscale/LAN HTTP+WebSocket reverse proxy.
const HostPreviewProxyAPIVersion = 10

const (
	DomainGit uint32 = 1 << iota
	DomainFiles
	DomainGitHub
	DomainTerminal
	DomainSchedules

	// DomainsAll is every domain this build implements.
	DomainsAll = DomainGit | DomainFiles | DomainGitHub | DomainTerminal
)

// Errors a host implementation returns. The remote server maps them onto the
// wire codes the client already knows.
var (
	// ErrUnknownProject means the host does not serve that project.
	ErrUnknownProject = errors.New("host: unknown project")
	// ErrNotReady means the host cannot answer yet, as before a machine
	// connection exists.
	ErrNotReady = errors.New("host: not ready")
	// ErrGitRepoInvalid means a requested repository is not an absolute path
	// under the project root, or Git does not name it as the worktree
	// toplevel.
	ErrGitRepoInvalid = errors.New("host: invalid git repository")
	// ErrGitPathInvalid means a status entry's path is not a clean
	// repository-relative path: an absolute path or one that escapes the
	// worktree. It travels as bad_request.
	ErrGitPathInvalid = errors.New("host: invalid git path")
	// ErrGitWatchUnavailable means this host cannot watch that repository's
	// filesystem (for example a target executed on another machine).
	ErrGitWatchUnavailable = errors.New("host: git watch unavailable")
	// ErrFileInvalid means a Files path is absolute, carries a NUL byte or
	// escapes the project root through "..".
	ErrFileInvalid = errors.New("host: invalid file request")
	// ErrFileNotRegular means a Files read named a directory or another
	// non-regular file. A panel browses the directory instead of showing an
	// error.
	ErrFileNotRegular = errors.New("host: file is not regular")
	ErrOutdated       = errors.New("host: interface too old")
)

// WireCodeFileNotRegular is the code a link returns for ErrFileNotRegular.
// The RemoteHost maps it back to the sentinel without importing the protocol
// package, so a panel sees one error either way.
const WireCodeFileNotRegular = "file_not_regular"

// Caps is what a host can do: its interface version and the domains it
// serves.
type Caps struct {
	Version     int    `json:"version"`
	Domains     uint32 `json:"domains"`
	ChatRestart *bool  `json:"chat_restart,omitempty"`
}

// Outdated reports that this client cannot read from the host. A host that
// predates the hello field reports version zero, which is below every version
// this client accepts.
func (c Caps) Outdated() bool { return c.Version < HostReadAPIVersion }

// HasWrites reports whether the host serves the write RPCs. A host below the
// write version keeps every read and its panels show the read-only badge.
func (c Caps) HasWrites() bool { return c.Version >= HostWriteAPIVersion }

// HasGitExtras reports whether the host serves stash listing, full-history
// search and the extra write kinds.
func (c Caps) HasGitExtras() bool { return c.Version >= HostGitExtrasAPIVersion }

// HasGitWatch reports whether the host can watch a repository on its own
// filesystem and push git.changed events.
func (c Caps) HasGitWatch() bool { return c.Version >= HostGitWatchAPIVersion }

// HasGitHubSearch reports whether the host serves repo-level PR search,
// checks, commit mapping and activity.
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

// Has reports whether the host serves one domain. A host that advertises no
// domains at all is treated as serving every domain: omitting the field is
// how a same-version host says "no exceptions".
func (c Caps) Has(domain uint32) bool { return c.Domains == 0 || c.Domains&domain != 0 }

// HostGitChange is one coalesced host-side watcher notification. Refs marks Git
// metadata (commits, refs, index...) changes; Error stops the watch and tells
// the client why, so it can fall back to manual refresh or retry later.
type HostGitChange struct {
	// Tree is the absolute checkout tree that changed, when the batch
	// touched exactly one watched tree (empty for refs/metadata batches).
	Tree   string
	Refs   bool
	Rescan bool
	Error  string
}

// GitCommitSummary is one row of the recent history. TimeMS is Unix
// milliseconds, the wire's unit; the panel converts to seconds.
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

// HostStash is one git stash entry. Ref is "stash@{n}"; TimeMS is Unix
// milliseconds, the wire's unit.
type HostStash struct {
	Ref     string `json:"ref"`
	Message string `json:"message"`
	TimeMS  int64  `json:"time_ms"`
}

// StashesResult is one stash list read.
type StashesResult struct {
	Stashes []HostStash `json:"stashes"`
}

// HostLogQuery narrows a full-history search.
type HostLogQuery struct {
	Text   string `json:"text,omitempty"`
	Author string `json:"author,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// LogSearchResult is one search page.
type LogSearchResult struct {
	Commits []GitCommitSummary `json:"commits"`
}

// StatusResult is one project's working-tree state with one page of history.
// Error carries the first command failure's text; the other sections still
// fill, exactly as the local Git panel has always behaved.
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
	// LogTruncated says the history read itself was cut, which is separate
	// from the working-tree status truncation above. The history banner and
	// the review note follow this field, not Truncated.
	LogTruncated bool               `json:"log_truncated,omitempty"`
	Entries      []Entry            `json:"entries"`
	Stat         Diff               `json:"stat"`
	Log          []GitCommitSummary `json:"log"`
	Error        string             `json:"error,omitempty"`
}

// FileDiffResult is one status entry's patch, split by where the change is.
// A whole-working-tree read also carries its untracked files here, so a
// remote read shows exactly what a local one does.
type FileDiffResult struct {
	Path             string           `json:"path"`
	Untracked        bool             `json:"untracked,omitempty"`
	Staged           Diff             `json:"staged"`
	Work             Diff             `json:"work"`
	UntrackedEntries []UntrackedEntry `json:"untracked_entries,omitempty"`
	// Truncated says the whole result was cut to fit one protocol frame, not
	// that one section's text was. A panel shows it as a "more changes were
	// not shown" band.
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

// DiffResult is one commit's patch. Error carries the failed read's text, as
// git.diff does for a file.
type DiffResult struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
	Note      string `json:"note,omitempty"`
	Error     string `json:"error,omitempty"`
}

// CommitResult is the wire shape of one commit patch. The Git interface
// returns a DiffResult; the remote server wraps it in this shape so the
// existing git.commit response is unchanged.
type CommitResult struct {
	ProjectID string `json:"project_id"`
	Hash      string `json:"hash"`
	Patch     Diff   `json:"patch"`
	Error     string `json:"error,omitempty"`
}

// ReposResult is one project's repository discovery. Root is the project's
// resolved path on the host. Paths are the absolute repository roots found
// under it, sorted; a project that is itself a repository reports that root.
// Limited says discovery stopped at its scan bounds. Error carries a
// discovery failure's text; the paths found so far remain.
type ReposResult struct {
	ProjectID string   `json:"project_id"`
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Limited   bool     `json:"limited,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// WorktreesResult is every worktree of a repository, the main one first. A
// failed command leaves the list empty and puts its text in Error; the panel
// hides the selector without touching the other sections.
type WorktreesResult struct {
	ProjectID string     `json:"project_id"`
	Worktrees []Worktree `json:"worktrees"`
	Error     string     `json:"error,omitempty"`
}

// BranchesResult is every local branch, the current one marked. It is best
// effort as WorktreesResult is.
type BranchesResult struct {
	ProjectID string   `json:"project_id"`
	Branches  []Branch `json:"branches"`
	Error     string   `json:"error,omitempty"`
}

// FilesSaveResult is one save's answer. Revision identifies the bytes now on
// disk, so the editor can save again without another read.
type FilesSaveResult struct {
	Revision string `json:"revision"`
}

// FilesListResult is one directory's listing. Path echoes the requested
// project-relative directory, empty for the project root. Entries is one
// level, dirs first and then by name on the wire; a panel sorts what it
// shows.
type FilesListResult struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

// DirEntry is one row of a DirList result: a name inside the requested
// directory, whether it is a directory (a symlink to one counts), and a
// file's size. The name is a base name; the caller joins it.
type DirEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size,omitempty"`
}

// DirListResult is one directory listing of the host's own filesystem. Path
// echoes the resolved absolute directory: an empty request lists the host
// user's home and answers with it.
type DirListResult struct {
	Path    string     `json:"path"`
	Entries []DirEntry `json:"entries"`
}

// FilesReadResult is one file's content. Size is the file's size on disk.
// Binary means the sample held a NUL byte or was not valid UTF-8, in which
// case Diff is empty. Truncated says the text was cut at MaxFilesReadBytes.
//
// Revision identifies the exact bytes read, so a save can refuse a file that
// changed underneath the editor. An empty revision means the file is not
// editable right now (a large, binary, linked or not-owned file).
//
// Image says the host read picture bytes; Data holds them. A remote host does
// not send bytes, so a remote image keeps the binary placeholder. ImageErr
// explains a picture whose bytes could not be recovered, so the panel can say
// why the thumbnail is missing.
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

// ChatTerminalInfo describes one chat-scoped terminal living on a host.
type ChatTerminalInfo struct {
	Address   string `json:"address"`
	ChatID    string `json:"chat_id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Cwd       string `json:"cwd,omitempty"`
	StartedAt int64  `json:"started_at,omitempty"`
}

// CreateChatTerminalReq starts a new chat-scoped login shell terminal.
// ProjectID is an optional hint for brand-new draft chats not yet persisted on
// the host; persisted chats always resolve their project from the host's store.
type CreateChatTerminalReq struct {
	ProjectID string `json:"project_id,omitempty"`
	// Cwd names the chat's bound workspace on the host. Empty uses the
	// project root. The host ignores a path outside the project root.
	Cwd string `json:"cwd,omitempty"`
}

// PullRequestQuery names one repo-level PR list. Scope is
// review_requested or authored; State is open (default) or all.
type HostPullRequestQuery struct {
	Scope string `json:"scope,omitempty"`
	State string `json:"state,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// HostGitHubReview is one submitted review on a PR. AtMS is Unix milliseconds.
type HostGitHubReview struct {
	Author string `json:"author"`
	State  string `json:"state"`
	Body   string `json:"body,omitempty"`
	AtMS   int64  `json:"at_ms,omitempty"`
}

// HostGitHubComment is one conversation comment on a PR. AtMS is Unix
// milliseconds.
type HostGitHubComment struct {
	Author string `json:"author"`
	Body   string `json:"body"`
	AtMS   int64  `json:"at_ms,omitempty"`
}

// HostGitHubActivity is one PR with its checks, reviews and comments.
type HostGitHubActivity struct {
	PR       GitHubPullRequest   `json:"pr"`
	Checks   []Check             `json:"checks,omitempty"`
	Reviews  []HostGitHubReview  `json:"reviews,omitempty"`
	Comments []HostGitHubComment `json:"comments,omitempty"`
}

// GitHubPullRequestsResult is one PR search page.
type GitHubPullRequestsResult struct {
	PRs []GitHubPullRequest `json:"prs,omitempty"`
}

// GitHubChecksResult is one PR's detailed checks.
type GitHubChecksResult struct {
	Checks []Check `json:"checks,omitempty"`
}

// GitHubPRCommitResult is the PR one commit belongs to, if any.
type GitHubPRCommitResult struct {
	PR *GitHubPullRequest `json:"pr,omitempty"`
}

// GitHubError is a fatal GitHub read state with the wire code Snapshot
// already uses (gh_missing, not_logged_in, no_remote, project_missing,
// git_missing). Callers read ErrorCode without importing the wire package.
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

// ErrorCode names the wire code.
func (e *GitHubError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

// GitHubRepo is the checkout the host inspected: its name and path on the
// host, its GitHub remote as owner/name when it has one, and its branch.
type GitHubRepo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Remote    string `json:"remote,omitempty"`
	HasRemote bool   `json:"has_remote,omitempty"`
	Branch    string `json:"branch,omitempty"`
}

// GitHubPullRequest is one branch's pull request with the checks rollup gh
// returned in the same read. UpdatedAtMS is Unix milliseconds.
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

// GitHubRun is one recent Actions run. CreatedAtMS is Unix milliseconds.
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

// GitHubIssue is one open issue row. UpdatedAtMS is Unix milliseconds.
type GitHubIssue struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	URL         string   `json:"url,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	Comments    int      `json:"comments"`
	UpdatedAtMS int64    `json:"updated_at_ms,omitempty"`
}

// GitHubSnapshotResult is one host-side read of a repository's GitHub state.
// Repo always describes the checkout the host inspected, even when a fatal
// state stopped the gh reads. ErrCode carries the fatal states a client
// renders specially ("gh_missing", "not_logged_in", "no_remote", and the
// project checks "project_missing" and "git_missing"); Error is the
// host-specific text for them. Section errors stay in their own fields, like
// github.Snapshot.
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

// TerminalAttachResult is one attachment's reply: the size the host's screen
// is drawn at. A client takes it before it reads the frames.
type TerminalAttachResult struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// Write kind names. Each one uses only the fields its comment lists.
const (
	// WriteStage stages one repository-relative path, deletion included.
	WriteStage = "stage"
	// WriteUnstage moves one path's changes back out of the index.
	WriteUnstage = "unstage"
	// WriteStageAll stages the whole working tree.
	WriteStageAll = "stage_all"
	// WriteUnstageAll unstages every staged path.
	WriteUnstageAll = "unstage_all"
	// WriteCommit commits the index with Message.
	WriteCommit = "commit"
	// WriteStash pushes the tracked changes into the stash with Message.
	WriteStash = "stash"
	// WriteDiscard restores one path from the index.
	WriteDiscard = "discard"
	// WriteSwitchBranch switches the worktree to the branch Name.
	WriteSwitchBranch = "switch_branch"
	// WriteCreateBranch creates branch Name from HEAD and switches to it.
	WriteCreateBranch = "create_branch"
	// WriteDeleteBranch deletes branch Name; Force is git's -D.
	WriteDeleteBranch = "delete_branch"
	// WriteAddWorktree adds a worktree at Worktree on Branch, which Create
	// makes new from HEAD.
	WriteAddWorktree = "add_worktree"
	// WriteRemoveWorktree removes the worktree at Worktree; Force discards
	// its uncommitted changes.
	WriteRemoveWorktree = "remove_worktree"
	// WriteFetch updates the remote-tracking refs.
	WriteFetch = "fetch"
	// WritePull fast-forwards the current branch from its upstream.
	WritePull = "pull"
	// WritePush publishes the current branch to its upstream.
	WritePush = "push"
	// WriteStashApply applies one stash entry and keeps it in the list.
	WriteStashApply = "stash_apply"
	// WriteStashPop applies one stash entry and drops it.
	WriteStashPop = "stash_pop"
	// WriteStashDrop drops one stash entry without touching the worktree.
	WriteStashDrop = "stash_drop"
	// WriteCherryPick applies Commit onto the current branch.
	WriteCherryPick = "cherry_pick"
	// WriteCherryPickAbort abandons a conflicted cherry-pick.
	WriteCherryPickAbort = "cherry_pick_abort"
)

// WriteOp is one repository mutation. Paths are repository-relative and
// slash-separated; Worktree is absolute on the host and must stay under the
// project root, like every other path a host accepts.
type WriteOp struct {
	Kind     string `json:"kind"`
	Path     string `json:"path,omitempty"`
	Message  string `json:"message,omitempty"`
	Name     string `json:"name,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Create   bool   `json:"create,omitempty"`
	Force    bool   `json:"force,omitempty"`
	// Ref names a stash entry (stash@{n}); Commit names a commit for
	// cherry-pick or the base of a new branch.
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// WriteResult is one write's answer. Error carries git's own refusal text, as
// a status read carries a failed command's; an empty result means the command
// finished.
type WriteResult struct {
	Error string `json:"error,omitempty"`
}

const FilesTimeout = 20 * time.Second

const GitHubLoadTimeout = 90 * time.Second

const FilesSearchDefaultLimit = 40

const FilesSearchTimeout = 5 * time.Second

const MaxTerminalRawBytes = 4 << 10

// ValidDirListPath reports whether raw is an acceptable DirList argument:
// empty (the host user's home) or an absolute path with no NUL bytes.
func ValidDirListPath(raw string) bool {
	if strings.IndexByte(raw, 0) >= 0 {
		return false
	}
	return raw == "" || filepath.IsAbs(raw)
}

// ErrUnknownChat means the requested chat id is empty or unknown.
var ErrUnknownChat = errors.New("host: unknown chat")

// ErrChatTerminalLimit means the chat already holds MaxChatTerminals open terminals.
var ErrChatTerminalLimit = errors.New("host: chat terminal limit reached")
