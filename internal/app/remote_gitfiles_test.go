package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/remote"
)

const (
	remoteGitFilesProjectID = "1a2b3c4d"
	remoteGitFilesChatID    = "abcdef21"
)

// remoteGitFilesTestBackend answers the host's Git and Files RPCs with fixed
// fixtures and records every request, so a test can assert what crossed the
// wire without a project on this machine. It embeds the live-link test
// backend, whose sync/chat methods keep the link and manager working; the
// embedded remote.Backend is nil, so any other method would panic if called.
type remoteGitFilesTestBackend struct {
	*remoteHostTestBackend

	panelMu sync.Mutex

	repos      remote.GitReposResult
	reposErr   error
	reposCalls []string
	holdRepos  chan struct{}

	status      remote.GitStatusResult
	statusErr   error
	statusCalls []remoteGitFilesStatusCall
	holdStatus  chan struct{}

	diffs     map[string]remote.GitFileDiffResult
	diffErr   map[string]error
	diffCalls []remoteGitFilesDiffCall

	commits     map[string]remote.GitCommitResult
	commitErr   map[string]error
	commitCalls []remoteGitFilesCommitCall
	holdCommit  chan struct{}

	snapshots     map[string]remote.GitHubSnapshotResult
	snapshotErr   map[string]error
	snapshotCalls []remoteGitFilesSnapshotCall
	holdSnapshot  chan struct{}

	lists     map[string]remote.FilesListResult
	listErr   map[string]error
	listCalls []remoteGitFilesListCall

	reads     map[string]remote.FilesReadResult
	readErr   map[string]error
	readCalls []remoteGitFilesReadCall

	writes   []remoteGitFilesWriteCall
	writeErr error

	saves   []remoteGitFilesSaveCall
	saveErr error

	imageResult remote.ChatImageResult
	imageErr    error
	imageCalls  []remoteGitFilesImageCall

	watchSupported bool
	watchCalls     []remoteGitFilesWatchCall
	watchStopCalls int
	watchOnChange  func(host.GitChange)
}

type remoteGitFilesWatchCall struct {
	ProjectID string
	Repo      string
}

type remoteGitFilesImageCall struct {
	ChatID string
	ItemID string
	Index  int
}

type remoteGitFilesStatusCall struct {
	ProjectID string
	Repo      string
	Limit     int
}

type remoteGitFilesDiffCall struct {
	ProjectID string
	Repo      string
	Entry     remote.GitEntry
}

// remoteGitFilesCommitCall is one git.commit request as the host saw it.
type remoteGitFilesCommitCall struct {
	ProjectID string
	Repo      string
	Hash      string
	Context   int
}

type remoteGitFilesListCall struct {
	ProjectID string
	Dir       string
}

type remoteGitFilesReadCall struct {
	ProjectID string
	Path      string
}

// remoteGitFilesWriteCall is one git.write request as the host saw it.
type remoteGitFilesWriteCall struct {
	ProjectID string
	Repo      string
	Op        host.WriteOp
}

// remoteGitFilesSaveCall is one files.save request as the host saw it.
type remoteGitFilesSaveCall struct {
	ProjectID string
	Path      string
	Text      string
	Revision  string
}

// remoteGitFilesSnapshotCall is one github.snapshot request as the host saw
// it. Repo is empty when the client asked for the project root.
type remoteGitFilesSnapshotCall struct {
	ProjectID string
	Repo      string
}

func newRemoteGitFilesTestBackend(svc *localDocsService) *remoteGitFilesTestBackend {
	return &remoteGitFilesTestBackend{
		remoteHostTestBackend: newRemoteHostTestBackend(svc),
		diffs:                 make(map[string]remote.GitFileDiffResult),
		diffErr:               make(map[string]error),
		commits:               make(map[string]remote.GitCommitResult),
		commitErr:             make(map[string]error),
		snapshots:             make(map[string]remote.GitHubSnapshotResult),
		snapshotErr:           make(map[string]error),
		lists:                 make(map[string]remote.FilesListResult),
		listErr:               make(map[string]error),
		reads:                 make(map[string]remote.FilesReadResult),
		readErr:               make(map[string]error),
	}
}

func (b *remoteGitFilesTestBackend) enableGitWatch() {
	b.panelMu.Lock()
	b.watchSupported = true
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) emitGitWatchChange(change host.GitChange) {
	b.panelMu.Lock()
	fn := b.watchOnChange
	b.panelMu.Unlock()
	if fn != nil {
		fn(change)
	}
}

func (b *remoteGitFilesTestBackend) gitWatchCalls() []remoteGitFilesWatchCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesWatchCall(nil), b.watchCalls...)
}

func (b *remoteGitFilesTestBackend) gitWatchStops() int {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return b.watchStopCalls
}

// setGitWriteError makes the next git.write fail with err as the host's
// answer, which is how an RPC-level refusal travels.
func (b *remoteGitFilesTestBackend) setGitWriteError(err error) {
	b.panelMu.Lock()
	b.writeErr = err
	b.panelMu.Unlock()
}

// setFilesSaveError makes the next files.save fail with err.
func (b *remoteGitFilesTestBackend) setFilesSaveError(err error) {
	b.panelMu.Lock()
	b.saveErr = err
	b.panelMu.Unlock()
}

// GitWrite records one git.write request and answers with the fixture's
// refusals: a set error, or git's own stderr text through WriteResult.Error.
func (b *remoteGitFilesTestBackend) GitWrite(projectID, repo string, op host.WriteOp) (host.WriteResult, error) {
	b.panelMu.Lock()
	b.writes = append(b.writes, remoteGitFilesWriteCall{ProjectID: projectID, Repo: repo, Op: op})
	err := b.writeErr
	b.panelMu.Unlock()
	if err != nil {
		return host.WriteResult{}, err
	}
	if op.Kind == host.WriteCommit && op.Message == "refuse: empty index" {
		return host.WriteResult{Error: "nothing to commit"}, nil
	}
	return host.WriteResult{}, nil
}

func (b *remoteGitFilesTestBackend) writeRequests() []remoteGitFilesWriteCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesWriteCall(nil), b.writes...)
}

// FilesSave records one files.save request and answers with a revision for
// the bytes it received.
func (b *remoteGitFilesTestBackend) FilesSave(projectID, path, text, revision string) (host.FilesSaveResult, error) {
	b.panelMu.Lock()
	b.saves = append(b.saves, remoteGitFilesSaveCall{ProjectID: projectID, Path: path, Text: text, Revision: revision})
	err := b.saveErr
	b.panelMu.Unlock()
	if err != nil {
		return host.FilesSaveResult{}, err
	}
	return host.FilesSaveResult{Revision: "host-" + revision + "-saved"}, nil
}

func (b *remoteGitFilesTestBackend) saveRequests() []remoteGitFilesSaveCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesSaveCall(nil), b.saves...)
}

func (b *remoteGitFilesTestBackend) setGitRepos(repos remote.GitReposResult) {
	b.panelMu.Lock()
	b.repos = repos
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) reposRequests() []string {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]string(nil), b.reposCalls...)
}

// holdGitRepos makes the next git.repos wait in the host handler until the
// returned release is called, so a test can close the panel mid-discovery.
func (b *remoteGitFilesTestBackend) holdGitRepos() func() {
	release := make(chan struct{})
	b.panelMu.Lock()
	b.holdRepos = release
	b.panelMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.panelMu.Lock()
			b.holdRepos = nil
			b.panelMu.Unlock()
			close(release)
		})
	}
}

func (b *remoteGitFilesTestBackend) setGitStatus(status remote.GitStatusResult) {
	b.panelMu.Lock()
	b.status = status
	b.panelMu.Unlock()
}

// holdGitStatus makes the next git.status wait in the host handler until the
// returned release is called, so a test can install the reply after a switch.
func (b *remoteGitFilesTestBackend) holdGitStatus() func() {
	release := make(chan struct{})
	b.panelMu.Lock()
	b.holdStatus = release
	b.panelMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.panelMu.Lock()
			b.holdStatus = nil
			b.panelMu.Unlock()
			close(release)
		})
	}
}

func (b *remoteGitFilesTestBackend) setGitDiff(path string, diff remote.GitFileDiffResult) {
	b.panelMu.Lock()
	b.diffs[path] = diff
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) setGitCommit(hash string, commit remote.GitCommitResult) {
	b.panelMu.Lock()
	b.commits[hash] = commit
	b.panelMu.Unlock()
}

// setGitCommitErr makes git.commit for hash fail with err; ErrUnsupported is
// how a host that predates the method answers it.
func (b *remoteGitFilesTestBackend) setGitCommitErr(hash string, err error) {
	b.panelMu.Lock()
	b.commitErr[hash] = err
	b.panelMu.Unlock()
}

// holdGitCommit makes the next git.commit wait in the host handler until the
// returned release is called, so a test can race a slow patch against a
// target switch.
func (b *remoteGitFilesTestBackend) holdGitCommit() func() {
	release := make(chan struct{})
	b.panelMu.Lock()
	b.holdCommit = release
	b.panelMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.panelMu.Lock()
			b.holdCommit = nil
			b.panelMu.Unlock()
			close(release)
		})
	}
}

// setGitReposErr makes the next git.repos fail with err; ErrUnsupported is
// how an older host answers the method.
func (b *remoteGitFilesTestBackend) setGitReposErr(err error) {
	b.panelMu.Lock()
	b.reposErr = err
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) setGitHubSnapshot(repo string, snap remote.GitHubSnapshotResult) {
	b.panelMu.Lock()
	b.snapshots[repo] = snap
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) setGitHubSnapshotErr(repo string, err error) {
	b.panelMu.Lock()
	b.snapshotErr[repo] = err
	b.panelMu.Unlock()
}

// holdGitHubSnapshot makes the next github.snapshot wait in the host handler
// until the returned release is called, so a test can install a reply after
// the panel moved to another chat.
func (b *remoteGitFilesTestBackend) holdGitHubSnapshot() func() {
	release := make(chan struct{})
	b.panelMu.Lock()
	b.holdSnapshot = release
	b.panelMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.panelMu.Lock()
			b.holdSnapshot = nil
			b.panelMu.Unlock()
			close(release)
		})
	}
}

func (b *remoteGitFilesTestBackend) Host() host.Host {
	return remoteGitFilesHost{b: b}
}

type remoteGitFilesHost struct{ b *remoteGitFilesTestBackend }

func (h remoteGitFilesHost) ID() string { return "test-host" }
func (h remoteGitFilesHost) Caps() host.Caps {
	return host.Caps{Version: host.HostAPIVersion, Domains: host.DomainsAll}
}
func (h remoteGitFilesHost) Git() host.Git                     { return remoteGitFilesGit{b: h.b} }
func (h remoteGitFilesHost) Files() host.Files                 { return remoteGitFilesFiles{b: h.b} }
func (h remoteGitFilesHost) GitHub() host.GitHub               { return remoteGitFilesGitHub{b: h.b} }
func (h remoteGitFilesHost) Terminal() host.Terminal           { return remoteGitFilesTerminal{} }
func (h remoteGitFilesHost) ChatTerminals() host.ChatTerminals { return nil }

func (h remoteGitFilesHost) WatchGit(_ context.Context, project host.ProjectRef, repo string, onChange func(host.GitChange)) (func(), error) {
	b := h.b
	b.panelMu.Lock()
	if !b.watchSupported {
		b.panelMu.Unlock()
		return nil, host.ErrGitWatchUnavailable
	}
	b.watchCalls = append(b.watchCalls, remoteGitFilesWatchCall{ProjectID: project.ProjectID, Repo: repo})
	b.watchOnChange = onChange
	b.panelMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.panelMu.Lock()
			b.watchStopCalls++
			b.watchOnChange = nil
			b.panelMu.Unlock()
		})
	}, nil
}

type remoteGitFilesGit struct{ b *remoteGitFilesTestBackend }

func (g remoteGitFilesGit) CanWrite() bool { return true }

func (g remoteGitFilesGit) Repos(_ context.Context, project host.ProjectRef) (host.ReposResult, error) {
	return g.b.GitRepos(project.ProjectID)
}

func (g remoteGitFilesGit) Status(_ context.Context, project host.ProjectRef, repo string, limit int) (host.StatusResult, error) {
	if repo != "" {
		return g.b.GitStatusRepo(project.ProjectID, repo, limit)
	}
	return g.b.GitStatus(project.ProjectID, limit)
}

func (g remoteGitFilesGit) Worktrees(_ context.Context, _ host.ProjectRef, _ string) (host.WorktreesResult, error) {
	return host.WorktreesResult{}, remote.ErrUnsupported
}

func (g remoteGitFilesGit) Branches(_ context.Context, _ host.ProjectRef, _ string) (host.BranchesResult, error) {
	return host.BranchesResult{}, remote.ErrUnsupported
}

func (g remoteGitFilesGit) Stashes(_ context.Context, _ host.ProjectRef, _ string) ([]host.Stash, error) {
	return nil, remote.ErrUnsupported
}

func (g remoteGitFilesGit) LogSearch(_ context.Context, _ host.ProjectRef, _ string, _ host.LogQuery) ([]host.CommitSummary, error) {
	return nil, remote.ErrUnsupported
}

func (g remoteGitFilesGit) FileDiff(_ context.Context, project host.ProjectRef, repo string, entry host.Entry, _ int) (host.FileDiffResult, error) {
	if repo != "" {
		return g.b.GitDiffRepo(project.ProjectID, repo, entry)
	}
	return g.b.GitDiff(project.ProjectID, entry)
}

func (g remoteGitFilesGit) CommitDiff(_ context.Context, project host.ProjectRef, repo, hash string, contextLines int) (host.DiffResult, error) {
	res, err := g.b.GitCommit(project.ProjectID, repo, hash, contextLines)
	if err != nil {
		return host.DiffResult{}, err
	}
	return host.DiffResult{
		Text:      res.Patch.Text,
		Truncated: res.Patch.Truncated,
		Note:      res.Patch.Note,
		Error:     res.Error,
	}, nil
}

func (g remoteGitFilesGit) WorktreeDiff(_ context.Context, _ host.ProjectRef, _ string, _ int) (host.FileDiffResult, error) {
	return host.FileDiffResult{}, remote.ErrUnsupported
}

func (g remoteGitFilesGit) Write(_ context.Context, project host.ProjectRef, repo string, op host.WriteOp) (host.WriteResult, error) {
	return g.b.GitWrite(project.ProjectID, repo, op)
}

type remoteGitFilesFiles struct{ b *remoteGitFilesTestBackend }

func (f remoteGitFilesFiles) CanWrite() bool { return true }

func (f remoteGitFilesFiles) List(_ context.Context, project host.ProjectRef, dir string) (host.FilesListResult, error) {
	return f.b.FilesList(project.ProjectID, dir)
}

func (f remoteGitFilesFiles) Read(_ context.Context, project host.ProjectRef, path string) (host.FilesReadResult, error) {
	return f.b.FilesRead(project.ProjectID, path)
}

func (f remoteGitFilesFiles) DirList(_ context.Context, _ string) (host.DirListResult, error) {
	return host.DirListResult{}, remote.ErrUnsupported
}

func (f remoteGitFilesFiles) Save(_ context.Context, project host.ProjectRef, path, text, revision string) (host.FilesSaveResult, error) {
	return f.b.FilesSave(project.ProjectID, path, text, revision)
}

type remoteGitFilesGitHub struct{ b *remoteGitFilesTestBackend }

func (gh remoteGitFilesGitHub) Snapshot(_ context.Context, project host.ProjectRef, repo string) (host.GitHubSnapshotResult, error) {
	return gh.b.GitHubSnapshot(project.ProjectID, repo)
}

func (remoteGitFilesGitHub) SearchPullRequests(context.Context, host.ProjectRef, string, host.PullRequestQuery) ([]host.GitHubPullRequest, error) {
	return nil, remote.ErrUnsupported
}

func (remoteGitFilesGitHub) PullRequestChecks(context.Context, host.ProjectRef, string, int) ([]host.GitHubCheck, error) {
	return nil, remote.ErrUnsupported
}

func (remoteGitFilesGitHub) PullRequestForCommit(context.Context, host.ProjectRef, string, string) (*host.GitHubPullRequest, error) {
	return nil, remote.ErrUnsupported
}

func (remoteGitFilesGitHub) PullRequestActivity(context.Context, host.ProjectRef, string, int) (host.GitHubActivity, error) {
	return host.GitHubActivity{}, remote.ErrUnsupported
}

type remoteGitFilesTerminal struct{}

func (remoteGitFilesTerminal) Attach(_ context.Context, _ host.ProjectRef, _, _ int) (host.Conn, error) {
	return nil, remote.ErrUnsupported
}

func (b *remoteGitFilesTestBackend) GitHubSnapshot(projectID, repo string) (remote.GitHubSnapshotResult, error) {
	b.panelMu.Lock()
	b.snapshotCalls = append(b.snapshotCalls, remoteGitFilesSnapshotCall{ProjectID: projectID, Repo: repo})
	snap, err, hold := b.snapshots[repo], b.snapshotErr[repo], b.holdSnapshot
	b.panelMu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-time.After(5 * time.Second):
		}
	}
	return snap, err
}

func (b *remoteGitFilesTestBackend) snapshotRequests() []remoteGitFilesSnapshotCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesSnapshotCall(nil), b.snapshotCalls...)
}

func (b *remoteGitFilesTestBackend) setFilesList(dir string, list remote.FilesListResult) {
	b.panelMu.Lock()
	b.lists[dir] = list
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) setFilesRead(path string, read remote.FilesReadResult) {
	b.panelMu.Lock()
	b.reads[path] = read
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) GitRepos(projectID string) (remote.GitReposResult, error) {
	b.panelMu.Lock()
	b.reposCalls = append(b.reposCalls, projectID)
	repos, err, hold := b.repos, b.reposErr, b.holdRepos
	b.panelMu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-time.After(5 * time.Second):
		}
	}
	return repos, err
}

func (b *remoteGitFilesTestBackend) GitStatus(projectID string, limit int) (remote.GitStatusResult, error) {
	b.panelMu.Lock()
	b.statusCalls = append(b.statusCalls, remoteGitFilesStatusCall{ProjectID: projectID, Limit: limit})
	status, err, hold := b.status, b.statusErr, b.holdStatus
	b.panelMu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-time.After(5 * time.Second):
		}
	}
	return pageGitStatus(status, limit), err
}

func (b *remoteGitFilesTestBackend) GitStatusRepo(projectID, repo string, limit int) (remote.GitStatusResult, error) {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	b.statusCalls = append(b.statusCalls, remoteGitFilesStatusCall{ProjectID: projectID, Repo: repo, Limit: limit})
	return pageGitStatus(b.status, limit), b.statusErr
}

// pageGitStatus emulates the host's history page: a request for a smaller
// page returns that many commits, so "load more" has to raise the limit to
// see more rows, exactly as repo.Log does on the host.
func pageGitStatus(status remote.GitStatusResult, limit int) remote.GitStatusResult {
	if limit <= 0 || limit >= len(status.Log) {
		return status
	}
	status.Log = status.Log[:limit]
	return status
}

func (b *remoteGitFilesTestBackend) GitDiff(projectID string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	b.diffCalls = append(b.diffCalls, remoteGitFilesDiffCall{ProjectID: projectID, Entry: entry})
	return b.diffs[entry.Path], b.diffErr[entry.Path]
}

func (b *remoteGitFilesTestBackend) GitDiffRepo(projectID, repo string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	b.diffCalls = append(b.diffCalls, remoteGitFilesDiffCall{ProjectID: projectID, Repo: repo, Entry: entry})
	return b.diffs[entry.Path], b.diffErr[entry.Path]
}

func (b *remoteGitFilesTestBackend) GitCommit(projectID, repo, hash string, context int) (remote.GitCommitResult, error) {
	b.panelMu.Lock()
	b.commitCalls = append(b.commitCalls, remoteGitFilesCommitCall{
		ProjectID: projectID, Repo: repo, Hash: hash, Context: context,
	})
	commit, err, hold := b.commits[hash], b.commitErr[hash], b.holdCommit
	b.panelMu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-time.After(5 * time.Second):
		}
	}
	return commit, err
}

func (b *remoteGitFilesTestBackend) FilesList(projectID, dir string) (remote.FilesListResult, error) {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	b.listCalls = append(b.listCalls, remoteGitFilesListCall{ProjectID: projectID, Dir: dir})
	return b.lists[dir], b.listErr[dir]
}

func (b *remoteGitFilesTestBackend) FilesRead(projectID, path string) (remote.FilesReadResult, error) {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	b.readCalls = append(b.readCalls, remoteGitFilesReadCall{ProjectID: projectID, Path: path})
	return b.reads[path], b.readErr[path]
}

func (b *remoteGitFilesTestBackend) statusRequests() []remoteGitFilesStatusCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesStatusCall(nil), b.statusCalls...)
}

func (b *remoteGitFilesTestBackend) diffRequests() []remoteGitFilesDiffCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesDiffCall(nil), b.diffCalls...)
}

func (b *remoteGitFilesTestBackend) commitRequests() []remoteGitFilesCommitCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesCommitCall(nil), b.commitCalls...)
}

func (b *remoteGitFilesTestBackend) listRequests() []remoteGitFilesListCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesListCall(nil), b.listCalls...)
}

func (b *remoteGitFilesTestBackend) setChatImage(result remote.ChatImageResult) {
	b.panelMu.Lock()
	b.imageResult = result
	b.panelMu.Unlock()
}

func (b *remoteGitFilesTestBackend) ChatImage(chatID, itemID string, index int) (remote.ChatImageResult, error) {
	b.panelMu.Lock()
	b.imageCalls = append(b.imageCalls, remoteGitFilesImageCall{ChatID: chatID, ItemID: itemID, Index: index})
	result, err := b.imageResult, b.imageErr
	b.panelMu.Unlock()
	if err != nil {
		return remote.ChatImageResult{}, err
	}
	if len(result.Data) == 0 {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	return result, nil
}

func (b *remoteGitFilesTestBackend) imageRequests() []remoteGitFilesImageCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesImageCall(nil), b.imageCalls...)
}

func (b *remoteGitFilesTestBackend) readRequests() []remoteGitFilesReadCall {
	b.panelMu.Lock()
	defer b.panelMu.Unlock()
	return append([]remoteGitFilesReadCall(nil), b.readCalls...)
}

// remoteGitFilesTestFixture is the live-link fixture with a fake host that
// can answer git.status, git.diff, files.list and files.read.
type remoteGitFilesTestFixture struct {
	t         *testing.T
	app       *App
	ui        *testUILoop
	manager   *remoteHostManager
	server    *remote.Server
	backend   *remoteGitFilesTestBackend
	hostSvc   *localDocsService
	clientSvc *localDocsService
	cancel    context.CancelFunc
}

// newRemoteGitFilesTestFixture starts a host on addr and pairs one client
// with it, with the active chat bound to the host and to a project id.
func newRemoteGitFilesTestFixture(t *testing.T, addr string) *remoteGitFilesTestFixture {
	t.Helper()
	return newRemoteGitFilesTestFixtureHostAPI(t, addr, 0)
}

// newRemoteGitFilesTestFixtureHostAPI is the same fixture with the host's
// hello host_api chosen by the test. A negative value omits the field, the
// way a host from before the field answers.
func newRemoteGitFilesTestFixtureHostAPI(t *testing.T, addr string, hostAPI int) *remoteGitFilesTestFixture {
	t.Helper()
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	backend := newRemoteGitFilesTestBackend(hostSvc)
	srv, certPEM := startRemoteGitFilesTestServer(t, hostSvc, backend, device, addr, hostAPI)
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
		DialTimeout:    250 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		mgr.stop()
		t.Fatalf("addHost: %v", err)
	}

	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{
		ID: remoteGitFilesChatID, Title: "remote", ProjectID: remoteGitFilesProjectID,
		HostID: hostSvc.DeviceID(), Host: "host",
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = remoteGitFilesChatID
	a.chat = c.items

	f := &remoteGitFilesTestFixture{
		t: t, app: a, ui: loop, manager: mgr, server: srv, backend: backend,
		hostSvc: hostSvc, clientSvc: clientSvc, cancel: cancel,
	}
	t.Cleanup(func() {
		f.ui.do(t, func() { a.stopRemoteChatLinks() })
		cancel()
		mgr.stop()
		loop.stop()
	})
	return f
}

// startRemoteGitFilesTestServer starts a real listener whose backend is the
// panel fake, so the link's RPCs reach fixed fixtures.
func startRemoteGitFilesTestServer(t *testing.T, svc *localDocsService, backend remote.Backend, device remote.Device, addr string, hostAPI int) (*remote.Server, []byte) {
	t.Helper()
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	srv := remote.New(remote.Config{
		Addr:        addr,
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: svc.WorkspaceID(),
		HostID:      svc.DeviceID(),
		HostKind:    "macos",
		HostAPI:     hostAPI,
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	return srv, certPEM
}

// online opens the live link and waits for it.
func (f *remoteGitFilesTestFixture) online() *remoteChatLink {
	f.t.Helper()
	f.ui.do(f.t, func() { f.app.syncRemoteChatLink() })
	return f.waitOnline()
}

// waitOnline waits for the active chat's link to reach online.
func (f *remoteGitFilesTestFixture) waitOnline() *remoteChatLink {
	f.t.Helper()
	var online *remoteChatLink
	waitFor(f.t, "the remote chat link to come online", 10*time.Second, func() bool {
		var l *remoteChatLink
		var state remoteChatState
		f.ui.do(f.t, func() {
			l = f.app.remoteChatLink()
			if l != nil {
				state = l.State()
			}
		})
		online = l
		return l != nil && state == remoteChatOnline
	})
	return online
}

// waitOffline waits for the active chat's link to stop claiming a connection.
func (f *remoteGitFilesTestFixture) waitOffline() {
	f.t.Helper()
	waitFor(f.t, "the remote chat link to read offline", 10*time.Second, func() bool {
		var offline bool
		f.ui.do(f.t, func() {
			l := f.app.remoteChatLink()
			offline = l == nil || l.State() == remoteChatOffline
		})
		return offline
	})
}

// waitGit polls one condition against the Git panel on the UI loop.
func (f *remoteGitFilesTestFixture) waitGit(what string, cond func(*App) bool) {
	f.t.Helper()
	waitFor(f.t, what, 10*time.Second, func() bool {
		var ok bool
		f.ui.do(f.t, func() { ok = cond(f.app) })
		return ok
	})
}

// waitFiles polls one condition against the Files panel on the UI loop.
func (f *remoteGitFilesTestFixture) waitFiles(what string, cond func(*App) bool) {
	f.t.Helper()
	waitFor(f.t, what, 10*time.Second, func() bool {
		var ok bool
		f.ui.do(f.t, func() { ok = cond(f.app) })
		return ok
	})
}

// gitData copies the Git panel's data on the UI loop.
func (f *remoteGitFilesTestFixture) gitData() gitData {
	var data gitData
	f.ui.do(f.t, func() { data = copyGitFilesData(f.app.git.data) })
	return data
}

// gitDiffState copies the inline patch's state on the UI loop.
func (f *remoteGitFilesTestFixture) gitDiffState() (git.FileDiff, int, string, bool, string) {
	var diff git.FileDiff
	var sections int
	var errText string
	var loading bool
	var selected string
	f.ui.do(f.t, func() {
		diff = f.app.git.diff
		sections = len(f.app.git.sections)
		errText = f.app.git.diffErr
		loading = f.app.git.diffLoading
		selected = f.app.git.selectedPath
	})
	return diff, sections, errText, loading, selected
}

// filesData copies the Files panel's data on the UI loop.
func (f *remoteGitFilesTestFixture) filesData() filesData {
	var data filesData
	f.ui.do(f.t, func() {
		data = f.app.files.data
		data.entries = append([]pathEntry(nil), f.app.files.data.entries...)
	})
	return data
}

// copyGitFilesData deep-copies the slices a test reads outside the UI loop.
func copyGitFilesData(data gitData) gitData {
	data.Status.Entries = append([]git.Entry(nil), data.Status.Entries...)
	data.Log.Commits = append([]git.Commit(nil), data.Log.Commits...)
	data.Worktrees = append([]git.Worktree(nil), data.Worktrees...)
	data.Branches = append([]git.Branch(nil), data.Branches...)
	return data
}
