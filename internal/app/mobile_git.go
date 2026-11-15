package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/git"
	"jijm/internal/remote"
)

// The phone's Git reads are read-only and run off the UI thread. Each
// command gets the Git panel's timeout; the whole read is bounded so a
// wedged machine still answers the connection.
const (
	remoteGitExecTimeout    = 20 * time.Second
	remoteGitLoadTimeout    = 45 * time.Second
	remoteGitCaptureTimeout = 10 * time.Second
)

// remoteGitTarget resolves what a Git read needs: the machine.exec caller
// and the project's machine and path. The App's hc state is UI-thread only,
// so the lookup is posted there and waited for on the calling (server)
// goroutine.
func (a *App) remoteGitTarget(projectID string) (execCaller, string, string, error) {
	type target struct {
		exec execCaller
		on   string
		cwd  string
		err  error
	}
	ch := make(chan target, 1)
	a.submit(func() {
		p, ok := a.projectByID(projectID)
		if !ok {
			ch <- target{err: remote.ErrUnknownProject}
			return
		}
		exec := a.projectExec()
		if exec == nil {
			ch <- target{err: remote.ErrNotReady}
			return
		}
		// hc names this machine with an empty address; the project's
		// display host says "local" for it.
		ch <- target{exec: exec, on: pathPickerOn(p.Host()), cwd: p.Path}
	})
	select {
	case t := <-ch:
		return t.exec, t.on, t.cwd, t.err
	case <-time.After(remoteGitCaptureTimeout):
		return nil, "", "", remote.ErrNotReady
	}
}

// GitRepos discovers the Git repositories one project contains. The project
// may itself be a repository or a container of several; Root is the path the
// host resolved and Paths are the repository roots found under it, sorted.
// The walk uses the same bounds as the local panel's discovery.
func (a *App) GitRepos(projectID string) (remote.GitReposResult, error) {
	exec, on, cwd, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitReposResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	root := gitResolvedRoot(on, cwd)
	discovery := discoverGitRepositories(ctx, exec, gitRequest{on: on, cwd: root})
	// Discovery seeds itself from the project path, so a project inside a
	// larger repository reports that parent. It is not a target this project
	// may read: keep only repositories at or under the root.
	paths := make([]string, 0, len(discovery.paths))
	for _, path := range discovery.paths {
		if pathWithin(root, path) {
			paths = append(paths, path)
		}
	}
	return remote.GitReposResult{
		ProjectID: projectID,
		Root:      root,
		Paths:     paths,
		Limited:   discovery.limited,
		Error:     discovery.err,
	}, nil
}

// gitResolvedRoot canonicalizes a local project root the way Git reports a
// repository's toplevel. A project on another machine, or a path that cannot
// be resolved here, keeps its cleaned configured form.
func gitResolvedRoot(on, root string) string {
	if on == "" {
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			return filepath.Clean(resolved)
		}
	}
	return filepath.Clean(root)
}

// validateGitRepo checks one requested repository against the project the
// host serves. The path must be absolute and stay under the project root,
// and Git itself must name it as the worktree toplevel; a subdirectory of a
// repository is not a repository target.
func (a *App) validateGitRepo(ctx context.Context, exec execCaller, on, root, repo string) (string, error) {
	if !filepath.IsAbs(repo) {
		return "", fmt.Errorf("%w: repository path %q is not absolute", remote.ErrGitRepoInvalid, repo)
	}
	repo = filepath.Clean(repo)
	root = gitResolvedRoot(on, root)
	rel, err := filepath.Rel(root, repo)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: repository %q is outside project %q", remote.ErrGitRepoInvalid, repo, root)
	}
	runner := hcGitRunner{exec: exec, timeout: remoteGitExecTimeout}
	res, err := runner.Exec(ctx, on, repo, []string{"git", "rev-parse", "--show-toplevel"})
	if err != nil {
		return "", err
	}
	top := filepath.Clean(strings.TrimSuffix(res.Stdout, "\n"))
	if res.Code != 0 || res.Truncated || top == "." || top != repo {
		return "", fmt.Errorf("%w: %q is not a repository root", remote.ErrGitRepoInvalid, repo)
	}
	return repo, nil
}

// GitStatus reads one project's working-tree state: status, the diffstat
// and one page of commits. limit is that page's size: zero keeps the
// panel's default, and a larger request is clamped to the panel's cap, so an
// old client still gets the page it always did. The first command error's
// text goes to Error while the other sections still fill, mirroring the Git
// panel.
func (a *App) GitStatus(projectID string, limit int) (remote.GitStatusResult, error) {
	exec, on, cwd, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitStatusResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	return gitStatusAt(ctx, projectID, exec, on, cwd, limit)
}

// GitStatusRepo is GitStatus for one discovered repository of a project. It
// validates the path against the project root and the repository toplevel
// before reading; an invalid target answers ErrGitRepoInvalid.
func (a *App) GitStatusRepo(projectID, repo string, limit int) (remote.GitStatusResult, error) {
	exec, on, root, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitStatusResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	cwd, err := a.validateGitRepo(ctx, exec, on, root, repo)
	if err != nil {
		return remote.GitStatusResult{}, err
	}
	return gitStatusAt(ctx, projectID, exec, on, cwd, limit)
}

// clampGitLogLimit keeps a requested page inside the panel's own bounds: a
// missing limit is the default first page, and no request outgrows the cap.
func clampGitLogLimit(limit int) int {
	if limit <= 0 {
		return gitLogLimit
	}
	return min(limit, gitLogMax)
}

// gitStatusAt is the status read shared by the project root and one
// repository target.
func gitStatusAt(ctx context.Context, projectID string, exec execCaller, on, cwd string, limit int) (remote.GitStatusResult, error) {
	repo := git.New(hcGitRunner{exec: exec, timeout: remoteGitExecTimeout}, on, cwd)

	result := remote.GitStatusResult{
		ProjectID: projectID,
		Entries:   []remote.GitEntry{},
		Log:       []remote.GitCommitSummary{},
	}
	var first error
	if status, statusErr := repo.Status(ctx); statusErr != nil {
		first = statusErr
	} else {
		result.Branch = status.Branch
		result.Upstream = status.Upstream
		result.UpstreamGone = status.UpstreamGone
		result.Detached = status.Detached
		result.NoCommits = status.NoCommits
		result.Ahead = status.Ahead
		result.Behind = status.Behind
		result.Changed = status.Changed
		result.Untracked = status.Untracked
		result.Truncated = status.Truncated
		for _, entry := range status.Entries {
			result.Entries = append(result.Entries, remote.GitEntry{
				X: entry.X, Y: entry.Y, Path: entry.Path, Orig: entry.Orig,
			})
		}
	}
	if stat, statErr := repo.DiffStat(ctx); statErr != nil {
		if first == nil {
			first = statErr
		}
	} else {
		result.Stat = remote.GitText{Text: stat.Text, Truncated: stat.Truncated, Note: stat.Note}
	}
	if log, logErr := repo.Log(ctx, clampGitLogLimit(limit)); logErr != nil {
		if first == nil {
			first = logErr
		}
	} else {
		for _, commit := range log.Commits {
			result.Log = append(result.Log, remote.GitCommitSummary{
				Hash:    commit.Hash,
				Short:   commit.Short,
				Subject: commit.Subject,
				Author:  commit.Author,
				TimeMS:  commit.Time * 1000,
			})
		}
	}
	if first != nil {
		result.Error = first.Error()
	}
	return result, nil
}

// GitDiff reads one status entry's patch, split into its staged and
// working-tree parts like the Git panel.
func (a *App) GitDiff(projectID string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	exec, on, cwd, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitFileDiffResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	return gitDiffAt(ctx, exec, on, cwd, entry)
}

// GitDiffRepo is GitDiff for one discovered repository of a project, with
// the same validation as GitStatusRepo.
func (a *App) GitDiffRepo(projectID, repo string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	exec, on, root, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitFileDiffResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	cwd, err := a.validateGitRepo(ctx, exec, on, root, repo)
	if err != nil {
		return remote.GitFileDiffResult{}, err
	}
	return gitDiffAt(ctx, exec, on, cwd, entry)
}

// GitCommit reads one commit's patch, against the project root when repo is
// empty and against a validated repository otherwise, the same targets
// git.status accepts. context is the unified diff height the client's inline
// patch asked for; zero keeps git's default. A failed read keeps git's stderr
// in Error, as git.diff does, so the panel shows the patch row's failure
// instead of dropping the whole history.
func (a *App) GitCommit(projectID, repo, hash string, contextLines int) (remote.GitCommitResult, error) {
	exec, on, root, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitCommitResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteGitLoadTimeout)
	defer cancel()
	cwd := root
	if repo != "" {
		cwd, err = a.validateGitRepo(ctx, exec, on, root, repo)
		if err != nil {
			return remote.GitCommitResult{}, err
		}
	}
	return gitCommitAt(ctx, projectID, exec, on, cwd, hash, contextLines)
}

// clampGitContext keeps a requested patch context height inside the panel's
// own choices, so a host never passes an unbounded --unified value through.
func clampGitContext(contextLines int) int {
	if contextLines <= 0 {
		return 0
	}
	widest := gitDiffContextOptions[len(gitDiffContextOptions)-1]
	return min(contextLines, widest)
}

// gitCommitAt is the commit patch read shared by the project root and one
// repository target.
func gitCommitAt(ctx context.Context, projectID string, exec execCaller, on, cwd, hash string, contextLines int) (remote.GitCommitResult, error) {
	repo := git.New(hcGitRunner{exec: exec, timeout: remoteGitExecTimeout}, on, cwd)
	repo.ContextLines = clampGitContext(contextLines)

	d, diffErr := repo.CommitDiff(ctx, hash)
	result := remote.GitCommitResult{
		ProjectID: projectID,
		Hash:      hash,
		Patch:     remote.GitText{Text: d.Text, Truncated: d.Truncated, Note: d.Note},
	}
	if diffErr != nil {
		result.Error = diffErr.Error()
	}
	return result, nil
}

// gitDiffAt is the patch read shared by the project root and one repository
// target.
func gitDiffAt(ctx context.Context, exec execCaller, on, cwd string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	repo := git.New(hcGitRunner{exec: exec, timeout: remoteGitExecTimeout}, on, cwd)

	fd, diffErr := repo.FileDiff(ctx, git.Entry{
		X: entry.X, Y: entry.Y, Path: entry.Path, Orig: entry.Orig,
	})
	result := remote.GitFileDiffResult{
		Path:      fd.Path,
		Untracked: fd.Untracked,
		Staged:    remote.GitText{Text: fd.Staged.Text, Truncated: fd.Staged.Truncated, Note: fd.Staged.Note},
		Work:      remote.GitText{Text: fd.Work.Text, Truncated: fd.Work.Truncated, Note: fd.Work.Note},
	}
	if diffErr != nil {
		result.Error = diffErr.Error()
	}
	return result, nil
}
