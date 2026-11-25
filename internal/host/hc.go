package host

import (
	"context"
	"time"

	"jijm/internal/git"
	githubpkg "jijm/internal/github"
	"jijm/internal/hc"
)

type ExecCaller interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

const HCGitTimeout = 20 * time.Second

type HCGitRunner struct {
	ExecCaller
	Timeout time.Duration
}

func HCGitRunnerFor(exec ExecCaller, timeout time.Duration) git.Runner {
	if exec == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = HCGitTimeout
	}
	return HCGitRunner{ExecCaller: exec, Timeout: timeout}
}

func (r HCGitRunner) Exec(ctx context.Context, on, cwd string, argv []string) (git.Result, error) {
	res, err := r.ExecCaller.Exec(ctx, hc.ExecSpec{
		On:      on,
		Cwd:     cwd,
		Argv:    argv,
		Timeout: r.Timeout,
	})
	if err != nil {
		return git.Result{}, err
	}
	code := -1
	if res.Code != nil {
		code = int(*res.Code)
	}
	return git.Result{
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		Code:      code,
		TimedOut:  res.TimedOut,
		Truncated: res.Truncated,
	}, nil
}

func HCGitHubDeps(exec func() ExecCaller, findGH func(string) (string, error), findGit func() (string, error), timeout time.Duration) GitHubDeps {
	return GitHubDeps{
		Runner: func(on string) githubpkg.Runner {
			var caller ExecCaller
			if exec != nil {
				caller = exec()
			}
			if caller == nil {
				return nil
			}
			return hcGitHubRunner{exec: caller, on: on, timeout: timeout}
		},
		FindGH:  findGH,
		FindGit: findGit,
		Timeout: timeout,
	}
}

type hcGitHubRunner struct {
	exec    ExecCaller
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
