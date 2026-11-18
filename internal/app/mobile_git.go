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
