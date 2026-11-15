package app

import (
	"context"

	"jijm/internal/host"
	"jijm/internal/remote"
)

// remoteGitLoadTimeout bounds one host-side Git read for the callers that
// still go through the older target helper.
const remoteGitLoadTimeout = gitLoadTimeout

// remoteGitTarget resolves what a Git read needs for an older caller: the
// machine.exec caller and the project's machine and path. The Git reads
// themselves no longer use it; the GitHub host read still does.
func (a *App) remoteGitTarget(projectID string) (execCaller, string, string, error) {
	target, err := a.resolveHostGitTarget(context.Background(), host.ProjectRef{ProjectID: projectID})
	if err != nil {
		return nil, "", "", err
	}
	runner, ok := target.Runner.(hcGitRunner)
	if !ok || runner.exec == nil {
		return nil, "", "", remote.ErrNotReady
	}
	return runner.exec, target.On, target.Cwd, nil
}

// validateGitRepo checks one requested repository against the project the
// host serves, through the shared host implementation.
func (a *App) validateGitRepo(ctx context.Context, exec execCaller, on, root, repo string) (string, error) {
	return host.ValidateGitRepo(ctx, hcGitRunner{exec: exec, timeout: gitExecTimeout}, on, root, repo)
}

// The Git RPC methods the host process serves. They are thin adapters over
// the shared LocalHost: no read logic lives here, so the desktop panel and a
// paired client see the same answers. The production server registers
// GitHost's methods through internal/remote's host table; these method names
// stay so App keeps satisfying remote.Backend.

func (a *App) GitRepos(projectID string) (remote.GitReposResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
	defer cancel()
	return a.GitHost().Git().Repos(ctx, host.ProjectRef{ProjectID: projectID})
}

// GitStatus reads the project root's Git state.
func (a *App) GitStatus(projectID string, limit int) (remote.GitStatusResult, error) {
	return a.gitStatusRepo(projectID, "", limit)
}

// GitStatusRepo is GitStatus for one discovered repository of a project.
func (a *App) GitStatusRepo(projectID, repo string, limit int) (remote.GitStatusResult, error) {
	return a.gitStatusRepo(projectID, repo, limit)
}

func (a *App) gitStatusRepo(projectID, repo string, limit int) (remote.GitStatusResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
	defer cancel()
	return a.GitHost().Git().Status(ctx, host.ProjectRef{ProjectID: projectID}, repo, limit)
}

// GitDiff reads the project root's patch for one status entry.
func (a *App) GitDiff(projectID string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	return a.gitDiffRepo(projectID, "", entry)
}

// GitDiffRepo is GitDiff for one discovered repository of a project.
func (a *App) GitDiffRepo(projectID, repo string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	return a.gitDiffRepo(projectID, repo, entry)
}

func (a *App) gitDiffRepo(projectID, repo string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
	defer cancel()
	return a.GitHost().Git().FileDiff(ctx, host.ProjectRef{ProjectID: projectID}, repo, entry, 0)
}

// GitCommit reads one commit's patch in the response shape the phone already
// decodes.
func (a *App) GitCommit(projectID, repo, hash string, contextLines int) (remote.GitCommitResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
	defer cancel()
	res, err := a.GitHost().Git().CommitDiff(ctx, host.ProjectRef{ProjectID: projectID}, repo, hash, contextLines)
	if err != nil {
		return remote.GitCommitResult{}, err
	}
	return remote.GitCommitResult{
		ProjectID: projectID,
		Hash:      hash,
		Patch:     remote.GitText{Text: res.Text, Truncated: res.Truncated, Note: res.Note},
		Error:     res.Error,
	}, nil
}
