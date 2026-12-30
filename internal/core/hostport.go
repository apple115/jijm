package core

import (
	"context"

	"jijm/internal/model"
)

type HostPort interface {
	ID() string
	Caps() model.Caps
	Git() GitPort
	Files() FilesPort
	GitHub() GitHubPort
	Terminal() TerminalPort
	ChatTerminals() ChatTerminalsPort
}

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
	FullTexts(ctx context.Context, project model.ProjectRef, repo string, req model.GitFullTextRequest) (model.GitFullTextResult, error)
	Write(ctx context.Context, project model.ProjectRef, repo string, op model.WriteOp) (model.WriteResult, error)
	CanWrite() bool
}

type GitWatcherPort interface {
	WatchGit(ctx context.Context, project model.ProjectRef, repo string, onChange func(model.HostGitChange)) (stop func(), err error)
}

type FilesPort interface {
	List(ctx context.Context, project model.ProjectRef, dir string) (model.FilesListResult, error)
	Read(ctx context.Context, project model.ProjectRef, path string) (model.FilesReadResult, error)
	Save(ctx context.Context, project model.ProjectRef, path, text, revision string) (model.FilesSaveResult, error)
	DirList(ctx context.Context, path string) (model.DirListResult, error)
	CanWrite() bool
}

type GitHubPort interface {
	Snapshot(ctx context.Context, project model.ProjectRef, repo string) (model.GitHubSnapshotResult, error)
	SearchPullRequests(ctx context.Context, project model.ProjectRef, repo string, q model.HostPullRequestQuery) ([]model.GitHubPullRequest, error)
	PullRequestChecks(ctx context.Context, project model.ProjectRef, repo string, number int) ([]model.Check, error)
	PullRequestForCommit(ctx context.Context, project model.ProjectRef, repo, hash string) (*model.GitHubPullRequest, error)
	PullRequestActivity(ctx context.Context, project model.ProjectRef, repo string, number int) (model.HostGitHubActivity, error)
}

type TerminalPort interface {
	Attach(ctx context.Context, target model.ProjectRef, cols, rows int) (TerminalConn, error)
}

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

// EnvironmentHost is implemented by hosts that expose multiple execution
// environments (such as a Windows host with WSL distributions and native Windows).
type EnvironmentHost interface {
	Environments(ctx context.Context) ([]model.HostEnvironment, error)
	DirListEnv(ctx context.Context, env, path string) (model.DirListResult, error)
}
