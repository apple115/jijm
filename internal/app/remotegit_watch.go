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

// remoteGitWatchState owns the active remote chat's host-side repository
// watch. The host watches the filesystem on its own machine (FSEvents on
// macOS, inotify on Linux) and pushes git.changed; the desktop reloads the
// same remote Git projection the panel already reads.
type remoteGitWatchState struct {
	// UI-thread fields.
	link        *remoteChatLink
	stopEvent   func()
	key         string
	unsupported bool
	warning     string
	detail      string

	// sendMu serializes git.watch calls so a newer target is applied after an
	// older one, never overwritten by it. seq fences callbacks from old calls.
	sendMu sync.Mutex
	seq    atomic.Uint64
}

// remoteGitLiveSupported reports whether the active remote chat's host
// advertises the host-side Git watcher and has not rejected it.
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

// remoteGitWatchWarning reports the active watch's warning for summary UI.
// It reads the UI-thread state without copying the struct's mutex.
func (a *App) remoteGitWatchWarning(link *remoteChatLink) (warning, tip string) {
	st := &a.remoteGitWatch
	if st.link == link && st.warning != "" {
		return st.warning, st.detail
	}
	return "", ""
}

// gitEffectiveRepo is the one checkout every git surface of this chat
// reads and watches: the panel's explicit worktree selection when set,
// otherwise the effective workspace (host-observed checkout unless the
// person dismissed it, else the saved binding). Empty means the host
// reads the project root.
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

// remoteLiveGitRepo is the host-side checkout this remote chat watches.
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

// syncRemoteLiveGit keeps one host-side Git watch pointed at the active
// remote chat's workspace. It runs on every publishUI (and on hello events);
// it only sends RPCs when the desired target changes.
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
	// The hello event carries the host's interface version. Wait for it on a
	// fresh connection instead of calling an older host blindly.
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

	// Load the status/stat for the composer chip even when no tools card is
	// open. Keep the same request guard the remote panel uses so a read
	// already in flight is not duplicated.
	readRepo := repo
	sameReq := a.git.req.runID == remoteGitRunID(target) && a.git.req.on == target.host &&
		samePathOrBothEmpty(a.git.req.repo, readRepo)
	if !sameReq || (!a.git.remote.loaded && !a.git.loading && !a.git.remote.reposBusy) {
		a.loadRemoteGit()
	}
}

// sendRemoteGitWatch starts one host-side watch for target. Calls are
// serialized so the newest target is the one left installed on the host.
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

// onRemoteGitWatchEvent handles the host's pushed Git watch events for the
// active link. "hello" means a new connection, so the previous watch died with
// it and must be armed again.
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
		// The host watches every tree of the repository and names the one
		// that changed. A change in another tree does not refresh the
		// checkout on screen; when the agent's observed move lands, the
		// watch re-arms on the new tree and this chat reloads there.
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

// stopRemoteGitWatch detaches the event subscription and best-effort unwatches
// the old link when the chat changes host or returns to a local project.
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
