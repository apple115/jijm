package host

import (
	"context"
	"strings"
	"sync/atomic"
	"time"
)

const ServerLookupTimeout = 10 * time.Second

type ProjectTarget struct {
	On  string
	Cwd string
}

type ProjectLookup func(projectID string) (ProjectTarget, bool)

type ServerConfig struct {
	ID          string
	Lookup      ProjectLookup
	Submit      func(func())
	Exec        func() ExecCaller
	ExecTimeout time.Duration
	Timeout     time.Duration
	Caps        Caps
	GitHub      GitHubDeps
	GitWatch    GitWatchDeps
	// GitRepoFactory builds working-tree readers; cmd wires internal/git.
	GitRepoFactory func(runner GitRunner, on, cwd string, contextLines int) GitRepo
	Terminal       TerminalConnector
	ChatTerminals  ChatTerminalsBackend
}

func NewServerHost(cfg ServerConfig) *LocalHost {
	h := NewLocalHost(cfg.ID, nil, nil, cfg.Caps)
	h.github = cfg.GitHub
	h.gitWatch = cfg.GitWatch
	h.gitRepoFactory = cfg.GitRepoFactory
	h.terminal = cfg.Terminal
	h.chatTerminals = cfg.ChatTerminals
	h.resolve = newServerResolver(cfg)
	return h
}

func (h *LocalHost) ResolveTarget(ctx context.Context, ref ProjectRef) (Target, error) {
	if h == nil {
		return Target{}, ErrNotReady
	}
	if h.resolve != nil {
		return h.resolve(ctx, ref)
	}
	return Target{On: ref.Machine, Cwd: ref.Cwd}, nil
}

func newServerResolver(cfg ServerConfig) Resolver {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = ServerLookupTimeout
	}
	return func(ctx context.Context, ref ProjectRef) (Target, error) {
		exec := cfg.Exec
		if exec == nil {
			exec = func() ExecCaller { return nil }
		}
		if strings.TrimSpace(ref.Cwd) != "" {
			return Target{
				On:     ref.Machine,
				Cwd:    ref.Cwd,
				Runner: HCGitRunnerFor(exec(), cfg.ExecTimeout),
			}, nil
		}
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return Target{}, err
		}
		resolveProject := cfg.Lookup
		if resolveProject == nil {
			return Target{}, ErrUnknownProject
		}
		type resolved struct {
			target Target
			err    error
		}
		var abandoned atomic.Bool
		ch := make(chan resolved, 1)
		lookup := func() {
			if abandoned.Load() || ctx.Err() != nil {
				return
			}
			p, ok := resolveProject(ref.ProjectID)
			if !ok {
				ch <- resolved{err: ErrUnknownProject}
				return
			}
			ch <- resolved{target: Target{
				On:     p.On,
				Cwd:    p.Cwd,
				Runner: HCGitRunnerFor(exec(), cfg.ExecTimeout),
			}}
		}
		if cfg.Submit != nil {
			cfg.Submit(lookup)
		} else {
			lookup()
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case r := <-ch:
			return r.target, r.err
		case <-ctx.Done():
			abandoned.Store(true)
			return Target{}, ctx.Err()
		case <-timer.C:
			abandoned.Store(true)
			return Target{}, ErrNotReady
		}
	}
}
