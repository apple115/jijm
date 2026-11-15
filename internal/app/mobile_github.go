package app

import (
	"context"
	"time"

	githubpkg "jijm/internal/github"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// The host's GitHub read (spec: remote GitHub inspector). The read itself
// lives in internal/host's GitHub domain, shared with the desktop panel: this
// file is the one adapter that gives it this process's executables.

// hostFindGH and hostFindGit resolve the host's executables. They are
// variables so a test can describe a host without gh. Production resolves
// through PATH and the fixed directories github.FindGH knows, never through
// the client's configured gh path.
var (
	hostFindGH  = githubpkg.FindGH
	hostFindGit = githubpkg.FindGit
)

var _ remote.Backend = (*App)(nil)

// hcGitHubRunner adapts machine.exec to github.Runner. Each command names its
// working directory; hc runs it on the project's machine.
type hcGitHubRunner struct {
	exec    execCaller
	on      string
	timeout time.Duration
}

func (r hcGitHubRunner) Run(ctx context.Context, dir string, argv []string) (githubpkg.Result, error) {
	res, err := r.exec.Exec(ctx, hc.ExecSpec{
		On:      r.on,
		Cwd:     dir,
		Argv:    argv,
		Timeout: r.timeout,
	})
	if err != nil {
		return githubpkg.Result{}, err
	}
	code := -1
	if res.Code != nil {
		code = int(*res.Code)
	}
	return githubpkg.Result{
		Stdout: res.Stdout, Stderr: res.Stderr, Code: code, TimedOut: res.TimedOut,
	}, nil
}

// hostGitHubDeps is the machine the server's GitHub reads run on: the
// project's own machine through machine.exec, with this host's executables
// resolved only for its own projects.
func (a *App) hostGitHubDeps() host.GitHubDeps {
	return host.GitHubDeps{
		Runner: func(on string) githubpkg.Runner {
			exec := a.gitExec()
			if exec == nil {
				return nil
			}
			return hcGitHubRunner{exec: exec, on: on, timeout: githubCommandTimeout}
		},
		FindGH:  hostFindGH,
		FindGit: hostFindGit,
		Timeout: githubCommandTimeout,
	}
}

// panelGitHubDeps is the desktop panel's read: this process runs gh and git
// directly, exactly as the tab always did, and remembers the gh path the
// person configured.
func (a *App) panelGitHubDeps() host.GitHubDeps {
	return host.GitHubDeps{
		FindGH: func(string) (string, error) {
			return hostFindGH(a.githubPath())
		},
		FindGit: hostFindGit,
		Timeout: githubCommandTimeout,
	}
}

// GitHubSnapshot is the host half of github.snapshot: the project path is
// resolved on this host, and repo, when set, must be an absolute repository
// root under that project. The response shape is the host result itself, so
// there is no second mapping to drift.
func (a *App) GitHubSnapshot(projectID, repo string) (remote.GitHubSnapshotResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), githubLoadTimeout)
	defer cancel()
	return a.Host().GitHub().Snapshot(ctx, host.ProjectRef{ProjectID: projectID}, repo)
}
