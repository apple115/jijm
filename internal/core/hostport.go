package core

import (
	"context"

	"jijm/internal/model"
)

// HostPort, GitPort, FilesPort, GitHubPort, TerminalPort,
// ChatTerminalsPort, GitWatcherPort and FileSearchPort are the host
// domain surfaces a remote server consumes. *host.LocalHost
// implements them; wire/result types live in internal/model.

// Host is one machine this app can read from.
type HostPort interface {
	ID() string
	Caps() model.Caps
	Git() GitPort
	Files() FilesPort
	GitHub() GitHubPort
	Terminal() TerminalPort
	ChatTerminals() ChatTerminalsPort
}

// Git is the Git domain. Every method is synchronous; the UI calls it on a
// background goroutine and submits the result back to the UI thread.
//
// Repo is an absolute path on the host; empty means the project root.
// Status reads a working-tree state with a history page of limit commits
// (zero keeps the default, larger requests are clamped). Worktrees and
// Branches are best-effort reads, as the local panel has always treated
// them. Write runs one repository mutation; a command git refuses is the
// repository's answer and rides in model.WriteResult.Error, not as an error.
// CanWrite gates every mutating entry point: a host below the write version
// answers false, so its panel can never stage, commit or push into a
// repository on this machine.
type GitPort interface {
	Repos(ctx context.Context, project model.ProjectRef) (model.ReposResult, error)
	Status(ctx context.Context, project model.ProjectRef, repo string, limit int) (model.StatusResult, error)
	Worktrees(ctx context.Context, project model.ProjectRef, repo string) (model.WorktreesResult, error)
	Branches(ctx context.Context, project model.ProjectRef, repo string) (model.BranchesResult, error)
	Stashes(ctx context.Context, project model.ProjectRef, repo string) ([]model.HostStash, error)
	LogSearch(ctx context.Context, project model.ProjectRef, repo string, q model.HostLogQuery) ([]model.GitCommitSummary, error)
	FileDiff(ctx context.Context, project model.ProjectRef, repo string, entry model.Entry, contextLines int) (model.FileDiffResult, error)
	CommitDiff(ctx context.Context, project model.ProjectRef, repo, hash string, contextLines int) (model.DiffResult, error)
	WorktreeDiff(ctx context.Context, project model.ProjectRef, repo string, contextLines int) (model.FileDiffResult, error)
	Write(ctx context.Context, project model.ProjectRef, repo string, op model.WriteOp) (model.WriteResult, error)
	CanWrite() bool
}

// GitWatcher is the optional host capability behind git.watch. WatchGit
// validates project/repo exactly like the read methods, starts a recursive
// filesystem watcher on the host machine, and returns a non-blocking stop
// function. Calling onChange after stop or context cancellation is harmless.
type GitWatcherPort interface {
	WatchGit(ctx context.Context, project model.ProjectRef, repo string, onChange func(model.HostGitChange)) (stop func(), err error)
}

// Files is the Files domain. Paths are project-relative and slash-separated,
// exactly as the wire names them; empty means the project root. Both
// implementations resolve and protect them against model.ProjectRef, so a panel
// never joins a local absolute path for a remote target.
//
// DirList names no project: it browses the host's own filesystem for the
// project picker, whose choice is where a project will live.
//
// Save writes one existing file's text through the same safety rules the read
// uses: the revision must match the bytes the editor opened, and the write
// replaces the file through a temporary file. CanWrite gates it: a host below
// the write version answers false, so its Files tab can never save into a
// file on this machine.
type FilesPort interface {
	List(ctx context.Context, project model.ProjectRef, dir string) (model.FilesListResult, error)
	Read(ctx context.Context, project model.ProjectRef, path string) (model.FilesReadResult, error)
	Save(ctx context.Context, project model.ProjectRef, path, text, revision string) (model.FilesSaveResult, error)
	DirList(ctx context.Context, path string) (model.DirListResult, error)
	CanWrite() bool
}

// GitHub is the GitHub domain: one repository's GitHub state as the
// inspector shows it. Repo is an absolute path on the host; empty means the
// project root. A missing gh, an unauthenticated gh and a checkout without a
// GitHub remote are not errors: they travel in the result's ErrCode and
// Error, which a panel turns into an actionable state.
type GitHubPort interface {
	Snapshot(ctx context.Context, project model.ProjectRef, repo string) (model.GitHubSnapshotResult, error)
	SearchPullRequests(ctx context.Context, project model.ProjectRef, repo string, q model.HostPullRequestQuery) ([]model.GitHubPullRequest, error)
	PullRequestChecks(ctx context.Context, project model.ProjectRef, repo string, number int) ([]model.Check, error)
	PullRequestForCommit(ctx context.Context, project model.ProjectRef, repo, hash string) (*model.GitHubPullRequest, error)
	PullRequestActivity(ctx context.Context, project model.ProjectRef, repo string, number int) (model.HostGitHubActivity, error)
}

// Terminal is the Terminal domain. Attach binds one terminal to a host screen:
// the personal shell when target.RunID is empty, otherwise that run's terminal.
// Cols and Rows are the size the view lays out at attach time.
type TerminalPort interface {
	Attach(ctx context.Context, target model.ProjectRef, cols, rows int) (TerminalConn, error)
}

// ChatTerminals is the chat-scoped terminal domain served by a Host.
type ChatTerminalsPort interface {
	Supported() bool
	List(ctx context.Context, chatID string) ([]model.ChatTerminalInfo, error)
	Create(ctx context.Context, chatID string, req model.CreateChatTerminalReq) (model.ChatTerminalInfo, error)
	Close(ctx context.Context, chatID, address string) error
	CloseAll(ctx context.Context, chatID string) error
}

type FileSearchPort interface {
	SearchFiles(ctx context.Context, project model.ProjectRef, query string, limit int) (model.FilesSearchResult, error)
	CanSearch() bool
}

type ScheduleHost interface {
	Schedule(context.Context, string, model.ScheduleRequest) (model.ScheduleResponse, error)
}

type ScheduleHandler func(context.Context, string, model.ScheduleRequest) (model.ScheduleResponse, error)
