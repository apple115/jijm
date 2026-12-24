package app

import (
	"context"
	"errors"
	"time"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/remote"
)

type execCaller interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

type hcGitRunner struct {
	exec    execCaller
	timeout time.Duration
}

func (a *App) gitExec() execCaller {
	if a.execOverride != nil {
		return a.execOverride
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

func (r hcGitRunner) Exec(ctx context.Context, on, cwd string, argv []string) (git.Result, error) {
	res, err := r.exec.Exec(ctx, hc.ExecSpec{
		On:      on,
		Cwd:     cwd,
		Argv:    argv,
		Timeout: r.timeout,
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

func remoteUnsupported(err error) bool {
	var protocolErr *remote.ProtocolError
	return errors.As(err, &protocolErr) && protocolErr.Code == "unsupported"
}
