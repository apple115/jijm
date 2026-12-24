package remote

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
	"strings"
)

type gitChangedEvent struct {
	ProjectID string `json:"project_id"`
	Repo      string `json:"repo,omitempty"`
	Tree      string `json:"tree,omitempty"`
	Refs      bool   `json:"refs,omitempty"`
	Rescan    bool   `json:"rescan,omitempty"`
	Error     string `json:"error,omitempty"`
}

type gitWatchResult struct{}

func (c *conn) replaceGitWatch() (uint64, context.Context, context.CancelFunc) {
	c.gitWatchMu.Lock()
	cancel := c.gitWatchCancel
	stop := c.gitWatchStop
	c.gitWatchCancel, c.gitWatchStop = nil, nil
	c.gitWatchSeq++
	seq := c.gitWatchSeq
	ctx, nextCancel := context.WithCancel(context.Background())
	c.gitWatchCancel = nextCancel
	c.gitWatchMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if stop != nil {
		stop()
	}
	return seq, ctx, nextCancel
}

func (c *conn) stopGitWatch() {
	c.gitWatchMu.Lock()
	cancel, stop := c.gitWatchCancel, c.gitWatchStop
	c.gitWatchCancel, c.gitWatchStop = nil, nil
	c.gitWatchSeq++
	c.gitWatchMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if stop != nil {
		stop()
	}
}

func (c *conn) gitWatchCurrent(seq uint64, ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	c.gitWatchMu.Lock()
	defer c.gitWatchMu.Unlock()
	return c.gitWatchSeq == seq && c.gitWatchCancel != nil
}

func (c *conn) clearGitWatch(seq uint64, cancel context.CancelFunc) {
	c.gitWatchMu.Lock()
	if c.gitWatchSeq == seq {
		c.gitWatchCancel, c.gitWatchStop = nil, nil
		c.gitWatchSeq++
	}
	c.gitWatchMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *conn) serveGitWatch(req request) {
	s := c.srv
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
	}
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	params.ProjectID = strings.TrimSpace(params.ProjectID)
	params.Repo = strings.TrimSpace(params.Repo)
	backend, ok := s.backend.(HostBackend)
	if !ok {
		c.respondError(req.ID, "unsupported", "git.watch is unavailable")
		return
	}
	h := backend.Host()
	if h == nil {
		c.respondError(req.ID, "unsupported", "git.watch is unavailable")
		return
	}
	watcher, ok := h.(core.GitWatcherPort)
	if !ok {
		c.respondError(req.ID, "unsupported", "git.watch is unavailable")
		return
	}
	seq, ctx, cancel := c.replaceGitWatch()
	go func() {
		stop, err := watcher.WatchGit(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, func(change model.HostGitChange) {
			if !c.gitWatchCurrent(seq, ctx) {
				return
			}
			select {
			case <-c.done:
				return
			default:
			}
			c.pushEvent("git.changed", gitChangedEvent{
				ProjectID: params.ProjectID,
				Repo:      params.Repo,
				Tree:      change.Tree,
				Refs:      change.Refs,
				Rescan:    change.Rescan,
				Error:     change.Error,
			})
		})
		if err != nil {
			current := c.gitWatchCurrent(seq, ctx)
			c.clearGitWatch(seq, cancel)
			if current {
				c.respondError(req.ID, errorCode(err), err.Error())
			} else {
				c.respondError(req.ID, "stale", "git watch replaced")
			}
			return
		}
		c.gitWatchMu.Lock()
		current := c.gitWatchSeq == seq && ctx.Err() == nil
		if current {
			c.gitWatchStop = stop
		}
		c.gitWatchMu.Unlock()
		if !current {
			if stop != nil {
				stop()
			}
			cancel()
			c.respondError(req.ID, "stale", "git watch replaced")
			return
		}
		c.respond(req.ID, gitWatchResult{})
	}()
}
