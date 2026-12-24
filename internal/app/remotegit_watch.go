package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"jijm/internal/i18n"
	"jijm/internal/remote"
)

type remoteGitWatchState struct {
	link        *remoteChatLink
	stopEvent   func()
	key         string
	unsupported bool
	warning     string
	detail      string

	sendMu sync.Mutex
	seq    atomic.Uint64
}

func (a *App) remoteGitLiveSupported(c *chatState) bool {
	if c == nil {
		return false
	}
	link := a.remoteChatLinkForHost(a.chatHostID(c))
	if link == nil || link.State() != remoteChatOnline || !link.HelloSeen() || !link.Caps().HasGitWatch() {
		return false
	}
	return !(a.remoteGitWatch.link == link && a.remoteGitWatch.unsupported)
}

func (a *App) remoteGitWatchWarning(link *remoteChatLink) (warning, tip string) {
	st := &a.remoteGitWatch
	if st.link == link && st.warning != "" {
		return st.warning, st.detail
	}
	return "", ""
}

func (a *App) gitEffectiveRepo(c *chatState) string {
	if target, ok := a.remoteGitPanelTarget(); ok && a.git.worktreeID == remoteGitRunID(target) && a.git.worktreePath != "" {
		return filepath.Clean(a.git.worktreePath)
	}
	repo, worktree := a.chatEffectiveWorkspace(c)
	if worktree != "" {
		return filepath.Clean(worktree)
	}
	if repo != "" {
		return filepath.Clean(repo)
	}
	return ""
}

func (a *App) remoteLiveGitRepo(c *chatState) string {
	repo := a.gitEffectiveRepo(c)
	if repo != "" {
		return repo
	}
	if target, ok := a.remoteGitPanelTarget(); ok {
		if a.git.worktreeID == remoteGitRunID(target) && a.git.worktreePath != "" {
			return filepath.Clean(a.git.worktreePath)
		}
		if r := remoteGitRepositoryFor(&a.git.repositories, target); r != "" {
			return filepath.Clean(r)
		}
	}
	return ""
}

func (a *App) syncRemoteLiveGit() {
	c := a.active()
	if c == nil {
		a.stopRemoteGitWatch()
		return
	}
	link := a.remoteChatLinkForHost(a.chatHostID(c))
	target, ok := a.remoteGitPanelTarget()
	if link == nil || !ok {
		a.stopRemoteGitWatch()
		return
	}
	st := &a.remoteGitWatch
	if st.link != link {
		a.stopRemoteGitWatch()
	}
	if st.stopEvent == nil {
		l := link
		st.link = l
		st.stopEvent = l.onEvent(func(ev remote.Event) { a.onRemoteGitWatchEvent(l, ev) })
	}

	if link.State() != remoteChatOnline || !link.HelloSeen() {
		return
	}
	if !link.Caps().HasGitWatch() {
		st.unsupported = true
		return
	}
	if st.unsupported {
		return
	}
	repo := a.remoteLiveGitRepo(c)
	key := link.record.HostID + "\x00" + target.projectID + "\x00" + repo
	if st.key == key {
		return
	}
	st.key = key
	st.warning, st.detail = "", ""
	a.sendRemoteGitWatch(link, target, key, repo)

	readRepo := repo
	sameReq := a.git.req.runID == remoteGitRunID(target) && a.git.req.on == target.host &&
		samePathOrBothEmpty(a.git.req.repo, readRepo)
	if !sameReq || (!a.git.remote.loaded && !a.git.loading && !a.git.remote.reposBusy) {
		a.loadRemoteGit()
	}
}

func (a *App) sendRemoteGitWatch(link *remoteChatLink, target remotePanelTarget, key, repo string) {
	st := &a.remoteGitWatch
	seq := st.seq.Add(1)
	projectID := target.projectID
	go func() {
		st.sendMu.Lock()
		if st.seq.Load() != seq {
			st.sendMu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		var result struct{}
		err := link.Call(ctx, "git.watch", map[string]any{
			"project_id": projectID,
			"repo":       repo,
		}, &result)
		cancel()
		st.sendMu.Unlock()
		a.submit(func() {
			if st.link != link || st.seq.Load() != seq {
				return
			}
			switch {
			case err == nil:
				st.warning, st.detail = "", ""
			case remoteUnsupported(err):
				st.unsupported = true
				st.warning, st.detail = "", ""
			default:
				st.warning = i18n.T("Watch failed", "监听异常")
				st.detail = err.Error()
			}
			a.publishUI()
		})
	}()
	_ = key
}

func (a *App) onRemoteGitWatchEvent(link *remoteChatLink, ev remote.Event) {
	st := &a.remoteGitWatch
	if st.link != link {
		return
	}
	switch ev.Name {
	case "hello":
		st.key = ""
		st.unsupported = false
		st.warning, st.detail = "", ""
		st.seq.Add(1)
		a.git.remote = remoteGitPanel{}
		a.syncRemoteLiveGit()
		a.publishUI()
	case "git.changed":
		var payload struct {
			ProjectID string `json:"project_id"`
			Repo      string `json:"repo"`
			Tree      string `json:"tree"`
			Refs      bool   `json:"refs"`
			Rescan    bool   `json:"rescan"`
			Error     string `json:"error"`
		}
		if err := json.Unmarshal(ev.Data, &payload); err != nil {
			return
		}
		c := a.active()
		if c == nil {
			return
		}
		target, ok := a.remoteGitPanelTarget()
		if !ok || payload.ProjectID != target.projectID {
			return
		}
		if !samePathOrBothEmpty(payload.Repo, a.remoteLiveGitRepo(c)) {
			return
		}

		if payload.Tree != "" && !samePath(payload.Tree, a.remoteLiveGitRepo(c)) {
			return
		}
		if payload.Error != "" {
			st.warning = i18n.T("Watch failed", "监听异常")
			st.detail = payload.Error
			a.publishUI()
			return
		}
		st.warning, st.detail = "", ""
		a.loadRemoteGit()
	}
}

func (a *App) stopRemoteGitWatch() {
	st := &a.remoteGitWatch
	if st.link == nil && st.stopEvent == nil && st.key == "" && !st.unsupported && st.warning == "" {
		return
	}
	if st.stopEvent != nil {
		st.stopEvent()
		st.stopEvent = nil
	}
	link := st.link
	hadKey := st.key != ""
	st.seq.Add(1)
	st.link = nil
	st.key = ""
	st.unsupported = false
	st.warning, st.detail = "", ""
	if link != nil && hadKey && link.State() == remoteChatOnline {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = link.Call(ctx, "git.unwatch", map[string]any{}, nil)
		}()
	}
}
