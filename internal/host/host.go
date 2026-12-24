// Package host is the app-layer capability interface. A panel asks a Host for
// one domain at a time; a local target and a remote target answer the same
// method names with the same types, so a panel never branches on where its
// data comes from.
//
// Batch 1 covered Git, batch 2 Files and GitHub, batch 3 Terminal. Computer
// still uses its older path; its domain bit exists so a host can say, once,
// which panels it serves.
package host

import (
	"context"

	"jijm/internal/model"
)

// Version consts are defined in internal/model; aliased here.
const (
	HostAPIVersion              = model.HostAPIVersion
	HostChatTerminalsAPIVersion = model.HostChatTerminalsAPIVersion
	HostSchedulesAPIVersion     = model.HostSchedulesAPIVersion
	HostGitExtrasAPIVersion     = model.HostGitExtrasAPIVersion
	HostGitWatchAPIVersion      = model.HostGitWatchAPIVersion
	HostGitHubSearchAPIVersion  = model.HostGitHubSearchAPIVersion
	HostReadAPIVersion          = model.HostReadAPIVersion
	HostWriteAPIVersion         = model.HostWriteAPIVersion
	HostChatCommandsAPIVersion  = model.HostChatCommandsAPIVersion
	HostTunnelAPIVersion        = model.HostTunnelAPIVersion
	HostChatRestartAPIVersion   = model.HostChatRestartAPIVersion
	HostFilesSearchAPIVersion   = model.HostFilesSearchAPIVersion
	HostChatBtwAPIVersion       = model.HostChatBtwAPIVersion
	HostPreviewProxyAPIVersion  = model.HostPreviewProxyAPIVersion
)

// Domain bits name the panels a host serves. A same-version host may omit a
// domain (a host without gh has no GitHub); its panels show one disabled state
// with the reason.
// Domain bits are defined in internal/model; aliased here.
const (
	DomainGit       = model.DomainGit
	DomainFiles     = model.DomainFiles
	DomainGitHub    = model.DomainGitHub
	DomainTerminal  = model.DomainTerminal
	DomainSchedules = model.DomainSchedules
	DomainsAll      = model.DomainsAll
)

// Errors a host implementation returns. The remote server maps them onto the
// wire codes the client already knows.
// Errors are defined in internal/model; aliased here.
var (
	ErrUnknownProject      = model.ErrUnknownProject
	ErrNotReady            = model.ErrNotReady
	ErrGitRepoInvalid      = model.ErrGitRepoInvalid
	ErrGitPathInvalid      = model.ErrGitPathInvalid
	ErrGitWatchUnavailable = model.ErrGitWatchUnavailable
	ErrFileInvalid         = model.ErrFileInvalid
	ErrFileNotRegular      = model.ErrFileNotRegular
	ErrOutdated            = model.ErrOutdated
)

const WireCodeFileNotRegular = model.WireCodeFileNotRegular

// Caps is defined in internal/model; aliased here.
type Caps = model.Caps

// ProjectRef is defined in internal/model; aliased here.
type ProjectRef = model.ProjectRef

// Host is one machine this app can read from.
type Host interface {
	ID() string
	Caps() Caps
	Git() Git
	Files() Files
	GitHub() GitHub
	Terminal() Terminal
	ChatTerminals() ChatTerminals
}

type GitChange = model.HostGitChange

// GitWatcher is the optional host capability behind git.watch. WatchGit
// validates project/repo exactly like the read methods, starts a recursive
// filesystem watcher on the host machine, and returns a non-blocking stop
// function. Calling onChange after stop or context cancellation is harmless.
type GitWatcher interface {
	WatchGit(ctx context.Context, project ProjectRef, repo string, onChange func(GitChange)) (stop func(), err error)
}

// Git is the Git domain. Every method is synchronous; the UI calls it on a
// background goroutine and submits the result back to the UI thread.
//
// Repo is an absolute path on the host; empty means the project root.
// Status reads a working-tree state with a history page of limit commits
// (zero keeps the default, larger requests are clamped). Worktrees and
// Branches are best-effort reads, as the local panel has always treated
// them. Write runs one repository mutation; a command git refuses is the
// repository's answer and rides in WriteResult.Error, not as an error.
// CanWrite gates every mutating entry point: a host below the write version
// answers false, so its panel can never stage, commit or push into a
// repository on this machine.
type Git interface {
	Repos(ctx context.Context, project ProjectRef) (ReposResult, error)
	Status(ctx context.Context, project ProjectRef, repo string, limit int) (StatusResult, error)
	Worktrees(ctx context.Context, project ProjectRef, repo string) (WorktreesResult, error)
	Branches(ctx context.Context, project ProjectRef, repo string) (BranchesResult, error)
	Stashes(ctx context.Context, project ProjectRef, repo string) ([]Stash, error)
	LogSearch(ctx context.Context, project ProjectRef, repo string, q LogQuery) ([]CommitSummary, error)
	FileDiff(ctx context.Context, project ProjectRef, repo string, entry Entry, contextLines int) (FileDiffResult, error)
	CommitDiff(ctx context.Context, project ProjectRef, repo, hash string, contextLines int) (DiffResult, error)
	WorktreeDiff(ctx context.Context, project ProjectRef, repo string, contextLines int) (FileDiffResult, error)
	Write(ctx context.Context, project ProjectRef, repo string, op WriteOp) (WriteResult, error)
	CanWrite() bool
}

// Entry is one porcelain v1 status row. Orig is the previous path of a
// rename or copy and is omitted otherwise.
type Entry = model.Entry

// Text is one block of Git output. Truncated says the text was cut before it
// could exceed one protocol frame; Note explains an empty text that still has
// something to say, as an untracked directory.
type Text = model.Diff

type CommitSummary = model.GitCommitSummary

type Stash = model.HostStash

type StashesResult = model.StashesResult

type LogQuery = model.HostLogQuery

type LogSearchResult = model.LogSearchResult

type StatusResult = model.StatusResult

type FileDiffResult = model.FileDiffResult

// UntrackedEntry is one untracked path of a whole-working-tree read. A
// directory has no patch: Dir is true and Diff.Note says why.
type UntrackedEntry = model.UntrackedEntry

type DiffResult = model.DiffResult

type CommitResult = model.CommitResult

type ReposResult = model.ReposResult

// Worktree is one entry of git worktree list --porcelain. Main marks the
// first one, which is the worktree a clone starts with.
type Worktree = model.Worktree

// Branch is one local branch. Current marks the branch HEAD is on; Upstream
// is its short upstream name, empty when the branch tracks nothing.
type Branch = model.Branch

type WorktreesResult = model.WorktreesResult

type BranchesResult = model.BranchesResult
