package app

import (
	"context"
	"errors"
	"time"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/remote"
)

// execCaller is the part of *hc.Client the Git adapter uses. It is an
// interface only so tests can record the request without a connection.
type execCaller interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

// hcGitRunner adapts machine.exec to git.Runner. hc has already decoded
// stdout and stderr; a nil exit code means a signal ended the program, so
// it maps to a failed exit and git.CommandError keeps the stderr.
type hcGitRunner struct {
	exec    execCaller
	timeout time.Duration
}

// gitExec is the machine.exec caller the panel runs git through: hc in
// production and execOverride in a test. It never returns a typed nil.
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

// remoteUnsupported reports that the host has no such method. It is the one
// per-method answer still handled quietly, for a host from before the
// interface version gate; an outdated host gets one upgrade prompt instead.
func remoteUnsupported(err error) bool {
	var protocolErr *remote.ProtocolError
	return errors.As(err, &protocolErr) && protocolErr.Code == "unsupported"
}
