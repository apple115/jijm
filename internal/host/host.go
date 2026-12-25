package host

import (
	"jijm/internal/core"
	"jijm/internal/model"
)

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

const (
	DomainGit       = model.DomainGit
	DomainFiles     = model.DomainFiles
	DomainGitHub    = model.DomainGitHub
	DomainTerminal  = model.DomainTerminal
	DomainSchedules = model.DomainSchedules
	DomainsAll      = model.DomainsAll
)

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

type Caps = model.Caps

type ProjectRef = model.ProjectRef

type Host = core.HostPort

type GitChange = model.HostGitChange

type GitWatcher = core.GitWatcherPort

type Git = core.GitPort

type Entry = model.Entry

type Text = model.Diff

type CommitSummary = model.GitCommitSummary

type Stash = model.HostStash

type StashesResult = model.StashesResult

type LogQuery = model.HostLogQuery

type LogSearchResult = model.LogSearchResult

type StatusResult = model.StatusResult

type FileDiffResult = model.FileDiffResult

type UntrackedEntry = model.UntrackedEntry

type DiffResult = model.DiffResult

type GitFullTextSection = model.GitFullTextSection

type GitFullTextRequest = model.GitFullTextRequest

type GitSectionFullText = model.GitSectionFullText

type GitFullTextResult = model.GitFullTextResult

type CommitResult = model.CommitResult

type ReposResult = model.ReposResult

type Worktree = model.Worktree

type Branch = model.Branch

type WorktreesResult = model.WorktreesResult

type BranchesResult = model.BranchesResult
