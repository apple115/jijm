package host

import (
	"context"
	"strings"
)

// Link is the request side of a live host connection. The app's remote chat
// link implements it, so the same path serves a chat and a panel with no
// extra adapter object.
type Link interface {
	Call(ctx context.Context, method string, params, result any) error
}

// RemoteHost is one paired machine. Every method speaks the existing wire
// method names and maps the reply into the same types LocalHost returns, so a
// panel cannot tell the two apart.
type RemoteHost struct {
	hostID string
	link   Link
	caps   Caps
}

// NewRemoteHost builds a host around one live link. Caps are what the host
// announced in its hello event; the caller reads them from the link so a
// reconnect with a different host build is reflected immediately.
func NewRemoteHost(id string, link Link, caps Caps) *RemoteHost {
	return &RemoteHost{hostID: id, link: link, caps: caps}
}

// ID names the host for display.
func (h *RemoteHost) ID() string {
	if h == nil {
		return ""
	}
	return h.hostID
}

// Caps reports the host's advertised interface version and domains.
func (h *RemoteHost) Caps() Caps {
	if h == nil {
		return Caps{}
	}
	return h.caps
}

// Git returns the Git domain.
func (h *RemoteHost) Git() Git { return remoteGit{host: h} }

// Files returns the Files domain.
func (h *RemoteHost) Files() Files { return remoteFiles{host: h} }

// GitHub returns the GitHub domain.
func (h *RemoteHost) GitHub() GitHub { return remoteGitHub{host: h} }

// Terminal returns the Terminal domain.
func (h *RemoteHost) Terminal() Terminal { return remoteTerminal{host: h} }

// ProjectTerminals returns the project-scoped terminal domain.
func (h *RemoteHost) ProjectTerminals() ProjectTerminals { return remoteProjectTerminals{host: h} }

// call forwards one method over the live link, answering ErrNotReady before a
// connection exists.
func (h *RemoteHost) call(ctx context.Context, method string, params, result any) error {
	if h == nil || h.link == nil {
		return ErrNotReady
	}
	return h.link.Call(ctx, method, params, result)
}

type remoteFiles struct {
	host *RemoteHost
}

// CanWrite reports whether the host serves the Files write RPC. A host below
// the write version keeps serving every read and answers false here, so its
// tab stays read-only with the badge.
func (f remoteFiles) CanWrite() bool {
	return f.host != nil && f.host.caps.HasWrites()
}

// List lists one project-relative directory on the host.
func (f remoteFiles) List(ctx context.Context, project ProjectRef, dir string) (FilesListResult, error) {
	var result FilesListResult
	if err := f.host.call(ctx, "files.list", map[string]any{
		"project_id": project.ProjectID,
		"dir":        dir,
	}, &result); err != nil {
		return FilesListResult{}, err
	}
	if result.Entries == nil {
		result.Entries = []FileEntry{}
	}
	return result, nil
}

// Read reads one project-relative file on the host.
func (f remoteFiles) Read(ctx context.Context, project ProjectRef, file string) (FilesReadResult, error) {
	var result FilesReadResult
	if err := f.host.call(ctx, "files.read", map[string]any{
		"project_id": project.ProjectID,
		"path":       file,
	}, &result); err != nil {
		// A directory is one panel state, not an error: map the wire's code
		// back to the same sentinel LocalHost returns.
		if coded, ok := err.(interface{ ErrorCode() string }); ok && coded.ErrorCode() == WireCodeFileNotRegular {
			return FilesReadResult{}, ErrFileNotRegular
		}
		return FilesReadResult{}, err
	}
	if len(result.ImageData) > 0 {
		result.Image = true
		result.Data = result.ImageData
	}
	return result, nil
}

// Save writes one project-relative file on the host through files.save. The
// revision is the one the read returned, so a file that changed underneath
// the draft is refused by the host rather than overwritten.
func (f remoteFiles) Save(ctx context.Context, project ProjectRef, path, text, revision string) (FilesSaveResult, error) {
	var result FilesSaveResult
	if err := f.host.call(ctx, "files.save", map[string]any{
		"project_id": project.ProjectID,
		"path":       path,
		"text":       text,
		"revision":   revision,
	}, &result); err != nil {
		return FilesSaveResult{}, err
	}
	return result, nil
}

// DirList browses the host's own filesystem for the project picker.
func (f remoteFiles) DirList(ctx context.Context, dir string) (DirListResult, error) {
	var result DirListResult
	if err := f.host.call(ctx, "dir.list", map[string]any{"path": dir}, &result); err != nil {
		return DirListResult{}, err
	}
	if result.Entries == nil {
		result.Entries = []DirEntry{}
	}
	return result, nil
}

type remoteGitHub struct {
	host *RemoteHost
}

// Snapshot reads one checkout's GitHub state on the host. Repo is an absolute
// path on that host; empty reads the project root.
func (g remoteGitHub) Snapshot(ctx context.Context, project ProjectRef, repo string) (GitHubSnapshotResult, error) {
	params := map[string]any{"project_id": project.ProjectID}
	if repo != "" {
		params["repo"] = repo
	}
	var result GitHubSnapshotResult
	if err := g.host.call(ctx, "github.snapshot", params, &result); err != nil {
		return GitHubSnapshotResult{}, err
	}
	return result, nil
}

// SearchPullRequests lists one repository's PRs on the host.
func (g remoteGitHub) SearchPullRequests(ctx context.Context, project ProjectRef, repo string, q PullRequestQuery) ([]GitHubPullRequest, error) {
	if g.host == nil || !g.host.caps.HasGitHubSearch() {
		return nil, ErrOutdated
	}
	params := map[string]any{
		"project_id": project.ProjectID,
		"scope":      q.Scope,
		"state":      q.State,
		"limit":      q.Limit,
	}
	if repo != "" {
		params["repo"] = repo
	}
	var result GitHubPullRequestsResult
	if err := g.host.call(ctx, "github.prs", params, &result); err != nil {
		return nil, err
	}
	if result.PRs == nil {
		result.PRs = []GitHubPullRequest{}
	}
	return result.PRs, nil
}

// PullRequestChecks reads one PR's checks on the host.
func (g remoteGitHub) PullRequestChecks(ctx context.Context, project ProjectRef, repo string, number int) ([]GitHubCheck, error) {
	if g.host == nil || !g.host.caps.HasGitHubSearch() {
		return nil, ErrOutdated
	}
	params := map[string]any{"project_id": project.ProjectID, "number": number}
	if repo != "" {
		params["repo"] = repo
	}
	var result GitHubChecksResult
	if err := g.host.call(ctx, "github.checks", params, &result); err != nil {
		return nil, err
	}
	if result.Checks == nil {
		result.Checks = []GitHubCheck{}
	}
	return result.Checks, nil
}

// PullRequestForCommit finds the PR one commit belongs to on the host.
func (g remoteGitHub) PullRequestForCommit(ctx context.Context, project ProjectRef, repo, hash string) (*GitHubPullRequest, error) {
	if g.host == nil || !g.host.caps.HasGitHubSearch() {
		return nil, ErrOutdated
	}
	params := map[string]any{"project_id": project.ProjectID, "hash": hash}
	if repo != "" {
		params["repo"] = repo
	}
	var result GitHubPRCommitResult
	if err := g.host.call(ctx, "github.prCommit", params, &result); err != nil {
		return nil, err
	}
	return result.PR, nil
}

// PullRequestActivity reads one PR's checks, reviews and comments on the
// host.
func (g remoteGitHub) PullRequestActivity(ctx context.Context, project ProjectRef, repo string, number int) (GitHubActivity, error) {
	if g.host == nil || !g.host.caps.HasGitHubSearch() {
		return GitHubActivity{}, ErrOutdated
	}
	params := map[string]any{"project_id": project.ProjectID, "number": number}
	if repo != "" {
		params["repo"] = repo
	}
	var result GitHubActivity
	if err := g.host.call(ctx, "github.prActivity", params, &result); err != nil {
		return GitHubActivity{}, err
	}
	return result, nil
}

type remoteGit struct {
	host *RemoteHost
}

// CanWrite reports whether the host serves the Git write RPC. Every write
// entry point asks this; a host below the write version keeps its panel
// read-only with the badge.
func (g remoteGit) CanWrite() bool {
	return g.host != nil && g.host.caps.HasWrites()
}

// Write runs one repository mutation on the host through git.write.
func (g remoteGit) Write(ctx context.Context, project ProjectRef, repo string, op WriteOp) (WriteResult, error) {
	if writeNeedsGitExtras(op) && (g.host == nil || !g.host.caps.HasGitExtras()) {
		return WriteResult{}, ErrOutdated
	}
	params := map[string]any{
		"project_id": project.ProjectID,
		"op":         op,
	}
	if repo != "" {
		params["repo"] = repo
	}
	var result WriteResult
	if err := g.call(ctx, "git.write", params, &result); err != nil {
		return WriteResult{}, err
	}
	return result, nil
}

func (g remoteGit) call(ctx context.Context, method string, params, result any) error {
	if g.host == nil || g.host.link == nil {
		return ErrNotReady
	}
	return g.host.link.Call(ctx, method, params, result)
}

// Repos discovers the repositories one project contains on the host.
func (g remoteGit) Repos(ctx context.Context, project ProjectRef) (ReposResult, error) {
	var result ReposResult
	err := g.call(ctx, "git.repos", map[string]any{"project_id": project.ProjectID}, &result)
	return result, err
}

// Status reads one project's working-tree state and a page of history.
func (g remoteGit) Status(ctx context.Context, project ProjectRef, repo string, limit int) (StatusResult, error) {
	params := map[string]any{
		"project_id": project.ProjectID,
		"limit":      limit,
	}
	if repo != "" {
		params["repo"] = repo
	}
	var result StatusResult
	if err := g.call(ctx, "git.status", params, &result); err != nil {
		return StatusResult{}, err
	}
	if result.Entries == nil {
		result.Entries = []Entry{}
	}
	if result.Log == nil {
		result.Log = []CommitSummary{}
	}
	return result, nil
}

// Worktrees lists every worktree of the repository on the host.
func (g remoteGit) Worktrees(ctx context.Context, project ProjectRef, repo string) (WorktreesResult, error) {
	params := map[string]any{"project_id": project.ProjectID}
	if repo != "" {
		params["repo"] = repo
	}
	var result WorktreesResult
	if err := g.call(ctx, "git.worktrees", params, &result); err != nil {
		return WorktreesResult{}, err
	}
	if result.Worktrees == nil {
		result.Worktrees = []Worktree{}
	}
	return result, nil
}

// Branches lists every local branch on the host.
func (g remoteGit) Branches(ctx context.Context, project ProjectRef, repo string) (BranchesResult, error) {
	params := map[string]any{"project_id": project.ProjectID}
	if repo != "" {
		params["repo"] = repo
	}
	var result BranchesResult
	if err := g.call(ctx, "git.branches", params, &result); err != nil {
		return BranchesResult{}, err
	}
	if result.Branches == nil {
		result.Branches = []Branch{}
	}
	return result, nil
}

// Stashes lists the repository's stash entries on the host.
func (g remoteGit) Stashes(ctx context.Context, project ProjectRef, repo string) ([]Stash, error) {
	if g.host == nil || !g.host.caps.HasGitExtras() {
		return nil, ErrOutdated
	}
	params := map[string]any{"project_id": project.ProjectID}
	if repo != "" {
		params["repo"] = repo
	}
	var result StashesResult
	if err := g.call(ctx, "git.stashes", params, &result); err != nil {
		return nil, err
	}
	if result.Stashes == nil {
		result.Stashes = []Stash{}
	}
	return result.Stashes, nil
}

// LogSearch searches the host's whole history.
func (g remoteGit) LogSearch(ctx context.Context, project ProjectRef, repo string, q LogQuery) ([]CommitSummary, error) {
	if g.host == nil || !g.host.caps.HasGitExtras() {
		return nil, ErrOutdated
	}
	params := map[string]any{
		"project_id": project.ProjectID,
		"text":       q.Text,
		"author":     q.Author,
		"limit":      q.Limit,
	}
	if repo != "" {
		params["repo"] = repo
	}
	var result LogSearchResult
	if err := g.call(ctx, "git.log", params, &result); err != nil {
		return nil, err
	}
	if result.Commits == nil {
		result.Commits = []CommitSummary{}
	}
	return result.Commits, nil
}

// writeNeedsGitExtras reports whether op is one of the writes added with
// the Git extras version. CreateBranch is an older kind that carries a new
// capability when Commit is set, so it is gated on the field, not the kind.
func writeNeedsGitExtras(op WriteOp) bool {
	switch op.Kind {
	case WriteStashApply, WriteStashPop, WriteStashDrop, WriteCherryPick, WriteCherryPickAbort:
		return true
	case WriteCreateBranch:
		return strings.TrimSpace(op.Commit) != ""
	}
	return false
}

// FileDiff reads one status entry's patch on the host.
func (g remoteGit) FileDiff(ctx context.Context, project ProjectRef, repo string, entry Entry, contextLines int) (FileDiffResult, error) {
	params := map[string]any{
		"project_id": project.ProjectID,
		"entry":      entry,
		"context":    contextLines,
	}
	if repo != "" {
		params["repo"] = repo
	}
	var result FileDiffResult
	if err := g.call(ctx, "git.diff", params, &result); err != nil {
		return FileDiffResult{}, err
	}
	if result.Path == "" {
		result.Path = entry.Path
	}
	return result, nil
}

// CommitDiff reads one commit's patch on the host.
func (g remoteGit) CommitDiff(ctx context.Context, project ProjectRef, repo, hash string, contextLines int) (DiffResult, error) {
	params := map[string]any{
		"project_id": project.ProjectID,
		"hash":       hash,
		"context":    contextLines,
	}
	if repo != "" {
		params["repo"] = repo
	}
	var result CommitResult
	if err := g.call(ctx, "git.commit", params, &result); err != nil {
		return DiffResult{}, err
	}
	return DiffResult{
		Text: result.Patch.Text, Truncated: result.Patch.Truncated,
		Note: result.Patch.Note, Error: result.Error,
	}, nil
}

// WorktreeDiff reads the whole working tree's patch on the host.
func (g remoteGit) WorktreeDiff(ctx context.Context, project ProjectRef, repo string, contextLines int) (FileDiffResult, error) {
	params := map[string]any{
		"project_id": project.ProjectID,
		"context":    contextLines,
	}
	if repo != "" {
		params["repo"] = repo
	}
	var result FileDiffResult
	err := g.call(ctx, "git.worktree", params, &result)
	return result, err
}

func (h *RemoteHost) ChatControl() ChatControl { return remoteChatControl{host: h} }

func (h *RemoteHost) Search() FileSearch { return remoteFileSearch{host: h} }

type remoteChatControl struct {
	host *RemoteHost
}

func (c remoteChatControl) CanRestart() bool {
	return c.host != nil && c.host.caps.HasChatRestart()
}

func (c remoteChatControl) Restart(ctx context.Context, chatID string) error {
	if !c.CanRestart() {
		return ErrOutdated
	}
	return c.host.call(ctx, "chat.restart", map[string]any{"chat_id": chatID}, &struct{}{})
}

type remoteFileSearch struct {
	host *RemoteHost
}

func (s remoteFileSearch) CanSearch() bool {
	return s.host != nil && s.host.caps.HasFilesSearch()
}

func (s remoteFileSearch) SearchFiles(ctx context.Context, project ProjectRef, query string, limit int) (FilesSearchResult, error) {
	if !s.CanSearch() {
		return FilesSearchResult{}, ErrOutdated
	}
	params := map[string]any{
		"project_id": project.ProjectID,
		"query":      query,
		"limit":      limit,
	}
	var result FilesSearchResult
	if err := s.host.call(ctx, "files.search", params, &result); err != nil {
		return FilesSearchResult{}, err
	}
	if result.Paths == nil {
		result.Paths = []string{}
	}
	return result, nil
}
