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
	"errors"

	"jijm/internal/git"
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

// Domain bits name the panels a host serves. A same-version host may omit a
// domain (a host without gh has no GitHub); its panels show one disabled state
// with the reason.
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

// ProjectRef is the target a panel reads from, not only a project id: the
// app chooses the LocalHost or one machine's RemoteHost from Machine, and Cwd
// carries a panel's worktree choice. ProjectID and RunID are the two
// selections the Git panel already follows.
type ProjectRef struct {
	ProjectID       string
	RunID           string
	TerminalAddress string
	Machine         string
	Cwd             string
}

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

// GitChange is one coalesced host-side watcher notification. Refs marks Git
// metadata (commits, refs, index...) changes; Error stops the watch and tells
// the client why, so it can fall back to manual refresh or retry later.
type GitChange struct {
	// Tree is the absolute checkout tree that changed, when the batch
	// touched exactly one watched tree (empty for refs/metadata batches).
	Tree   string
	Refs   bool
	Rescan bool
	Error  string
}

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
type Entry = git.Entry

// Text is one block of Git output. Truncated says the text was cut before it
// could exceed one protocol frame; Note explains an empty text that still has
// something to say, as an untracked directory.
type Text = git.Diff

// CommitSummary is one row of the recent history. TimeMS is Unix
// milliseconds, the wire's unit; the panel converts to seconds.
type CommitSummary struct {
	Hash    string `json:"hash"`
	Short   string `json:"short"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Email   string `json:"email,omitempty"`
	Parents string `json:"parents,omitempty"`
	Refs    string `json:"refs,omitempty"`
	TimeMS  int64  `json:"time_ms"`
}

// Stash is one git stash entry. Ref is "stash@{n}"; TimeMS is Unix
// milliseconds, the wire's unit.
type Stash struct {
	Ref     string `json:"ref"`
	Message string `json:"message"`
	TimeMS  int64  `json:"time_ms"`
}

// StashesResult is one stash list read.
type StashesResult struct {
	Stashes []Stash `json:"stashes"`
}

// LogQuery narrows a full-history search.
type LogQuery struct {
	Text   string `json:"text,omitempty"`
	Author string `json:"author,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// LogSearchResult is one search page.
type LogSearchResult struct {
	Commits []CommitSummary `json:"commits"`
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
	LogTruncated bool            `json:"log_truncated,omitempty"`
	Entries      []Entry         `json:"entries"`
	Stat         Text            `json:"stat"`
	Log          []CommitSummary `json:"log"`
	Error        string          `json:"error,omitempty"`
}

// FileDiffResult is one status entry's patch, split by where the change is.
// A whole-working-tree read also carries its untracked files here, so a
// remote read shows exactly what a local one does.
type FileDiffResult struct {
	Path             string           `json:"path"`
	Untracked        bool             `json:"untracked,omitempty"`
	Staged           Text             `json:"staged"`
	Work             Text             `json:"work"`
	UntrackedEntries []UntrackedEntry `json:"untracked_entries,omitempty"`
	// Truncated says the whole result was cut to fit one protocol frame, not
	// that one section's text was. A panel shows it as a "more changes were
	// not shown" band.
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
}

// UntrackedEntry is one untracked path of a whole-working-tree read. A
// directory has no patch: Dir is true and Diff.Note says why.
type UntrackedEntry = git.UntrackedEntry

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
	Patch     Text   `json:"patch"`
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

// Worktree is one entry of git worktree list --porcelain. Main marks the
// first one, which is the worktree a clone starts with.
type Worktree = git.Worktree

// Branch is one local branch. Current marks the branch HEAD is on; Upstream
// is its short upstream name, empty when the branch tracks nothing.
type Branch = git.Branch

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
