package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/remote"
)

type remotePanelTarget struct {
	link      *remoteChatLink
	chatID    string
	projectID string
	host      string
}

type remoteGitPanel struct {
	target  remotePanelTarget
	known   bool
	online  bool
	started bool
	loaded  bool

	reposLoaded bool
	reposBusy   bool
}

func (a *App) remoteChatProject(c *chatState) string {
	if !a.chatIsRemote(c) {
		return ""
	}
	return strings.TrimSpace(c.meta.ProjectID)
}

func remoteHostName(c *chatState) string {
	if name := strings.TrimSpace(c.meta.Host); name != "" {
		return name
	}
	return strings.TrimSpace(c.meta.HostID)
}

func (a *App) remotePanelSource() (remotePanelTarget, bool) {
	c := a.active()
	projectID := a.remoteChatProject(c)
	l := a.remoteChatLink()
	if c == nil || projectID == "" || l == nil {
		return remotePanelTarget{}, false
	}
	return remotePanelTarget{link: l, chatID: c.meta.ID, projectID: projectID, host: remoteHostName(c)}, true
}

func (a *App) remoteGitPanelTarget() (remotePanelTarget, bool) {
	return a.remotePanelSource()
}

func remoteGitRunID(target remotePanelTarget) string {
	return "remote:" + target.projectID
}

func sameRemoteGitTarget(a, b remotePanelTarget) bool {
	return a.link == b.link && a.projectID == b.projectID
}

func (a *App) loadRemoteGit() {
	target, ok := a.remoteGitPanelTarget()
	if !ok {
		a.git.remote = remoteGitPanel{}
		a.dropRemoteGitData()
		return
	}
	if !a.git.remote.known || !sameRemoteGitTarget(a.git.remote.target, target) {
		a.resetRemoteGitData()
		a.resetRemoteGitRepositories()
	}
	a.git.remote.target = target
	a.git.remote.known = true
	a.git.remote.online = target.link.State() == remoteChatOnline
	if !a.git.remote.online {
		a.dropRemoteGitData()
		a.git.remote.started = false
		a.git.remote.loaded = false
		return
	}

	if a.git.remote.reposLoaded &&
		(a.git.repositories.base.runID != remoteGitRunID(target) || a.git.repositories.base.on != target.host) {
		a.git.remote.reposLoaded = false
		a.git.remote.reposBusy = false
	}

	if !a.git.remote.reposLoaded {
		a.git.loading = true
		if a.git.remote.reposBusy {
			return
		}
		a.startRemoteGitReposLoad()
		return
	}

	repo := remoteGitRepositoryFor(&a.git.repositories, target)
	if eff := a.gitEffectiveRepo(a.active()); eff != "" {

		repo = eff
	}
	cwd := a.git.repositories.base.cwd
	if repo != "" {
		cwd = repo
	}
	a.git.seq++
	a.git.loading = true
	a.git.pending = false
	a.git.req = gitRequest{
		seq: a.git.seq, runID: remoteGitRunID(target), on: target.host,
		cwd: cwd, repo: repo,
	}
	if a.git.busy {
		a.git.pending = true
		return
	}
	a.startGitLoad()
}

func remoteGitRepositoryFor(r *gitRepositories, target remotePanelTarget) string {
	if r.base.runID != remoteGitRunID(target) || r.base.on != target.host {
		return ""
	}
	return r.selected
}

func (a *App) resetRemoteGitData() {
	a.git.seq++
	a.git.req = gitRequest{}
	a.git.pending = false
	a.git.data = gitData{}
	a.git.selectedPath = ""
	a.git.selectedRow = -1
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.git.commitNote = ""
	a.git.worktreePath = ""
	a.git.worktreeID = ""
	a.clearGitDiff()

	a.git.logSeq++
	a.git.logLimit = gitLogLimit
	a.git.logBusy = false
	a.git.logPending = false
	a.git.logLoading = false
	a.git.logErr = ""
	a.git.logReq = gitLogRequest{}
}

func (a *App) resetRemoteGitRepositories() {
	a.git.repositories = gitRepositories{seq: a.git.repositories.seq + 1}
	a.git.remote.reposLoaded = false
	a.git.remote.reposBusy = false
}

func (a *App) startRemoteGitReposLoad() {
	if !a.gitReadsActive() || a.git.remote.reposBusy {
		return
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok || !sameRemoteGitTarget(target, a.git.remote.target) || target.link.State() != remoteChatOnline {
		a.git.loading = false
		return
	}
	seq := a.git.repositories.seq
	a.git.repositories.loading = true
	a.git.repositories.err = ""
	a.git.remote.reposBusy = true
	a.git.remote.started = true
	hostGit := a.remoteHost(target).Git()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		res, err := hostGit.Repos(ctx, host.ProjectRef{ProjectID: target.projectID})
		a.submit(func() { a.applyRemoteGitReposResult(seq, target, res, err) })
	}()
}

func (a *App) applyRemoteGitReposResult(seq int, target remotePanelTarget, res host.ReposResult, err error) {
	r := &a.git.repositories
	if seq != r.seq {

		if !r.loading && a.git.remote.reposBusy {
			a.git.remote.reposBusy = false
			a.git.loading = false
			if a.git.open && a.git.remote.known && a.git.remote.online && !a.git.remote.reposLoaded {
				a.loadRemoteGit()
			}
		}
		return
	}
	current, ok := a.remoteGitPanelTarget()
	if !ok || !sameRemoteGitTarget(current, target) || target.link.State() != remoteChatOnline {
		a.git.remote.reposBusy = false
		r.loading = false
		a.git.loading = false
		return
	}
	a.git.remote.reposBusy = false
	a.git.remote.reposLoaded = true
	r.loading = false
	r.err = ""
	r.limited = res.Limited
	root := strings.TrimSpace(res.Root)
	if root != "" {
		root = filepath.Clean(root)
	}

	r.paths = make([]string, 0, len(res.Paths))
	for _, path := range res.Paths {
		if root != "" && !pathWithin(root, path) {
			continue
		}
		r.paths = append(r.paths, path)
	}
	if res.Error != "" {
		r.err = res.Error
	}
	if err != nil {
		var protocolErr *remote.ProtocolError
		if !errors.As(err, &protocolErr) || protocolErr.Code != "unsupported" {
			r.err = err.Error()
		}
	}
	r.base = gitRequest{runID: remoteGitRunID(target), on: target.host, cwd: root}
	r.selected = ""
	restored, bound := a.restoreRemoteActiveChatWorkspace(target, root, r.paths, r.limited)
	if !restored {
		if root != "" {
			for _, path := range r.paths {
				if filepath.Clean(path) == root {
					r.selected = path
					break
				}
			}
		}
		if r.selected == "" && len(r.paths) > 0 {
			r.selected = r.paths[0]
		}
	}
	if bound {
		a.publishUI()
	}
	a.loadRemoteGit()
}

func (a *App) dropRemoteGitData() {
	a.git.seq++
	a.git.loading = false
	a.git.pending = false
	a.git.data = gitData{}
	a.git.remote.loaded = false
	a.git.selectedPath = ""
	a.git.selectedRow = -1
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.git.commitNote = ""
	a.clearGitDiff()
	a.git.logSeq++
	a.git.logLimit = gitLogLimit
	a.git.logBusy = false
	a.git.logPending = false
	a.git.logLoading = false
	a.git.logErr = ""
	a.git.logReq = gitLogRequest{}
	a.resetRemoteGitRepositories()
}

func (a *App) syncRemoteGitPanel() {
	if !a.gitReadsActive() || !a.chatIsRemote(a.active()) {
		return
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok {
		if a.git.remote.known || a.git.remote.started {
			a.git.remote = remoteGitPanel{}
			a.dropRemoteGitData()
		}
		return
	}
	online := target.link.State() == remoteChatOnline
	same := a.git.remote.known && sameRemoteGitTarget(a.git.remote.target, target)
	wasOnline := a.git.remote.known && a.git.remote.online
	a.git.remote.target, a.git.remote.known, a.git.remote.online = target, true, online
	if !online {

		if !same || a.git.remote.loaded || a.git.loading ||
			len(a.git.repositories.paths) > 0 || a.git.repositories.selected != "" {
			a.dropRemoteGitData()
		}
		a.git.remote.started = false
		a.git.remote.loaded = false
		a.git.remote.reposLoaded = false
		a.git.remote.reposBusy = false
		return
	}
	if same && a.git.remote.started {
		if !wasOnline {

			a.loadRemoteGit()
			return
		}
		if online && a.git.remote.reposLoaded {

			repo := remoteGitRepositoryFor(&a.git.repositories, target)
			if a.git.worktreePath != "" && a.git.worktreeID == remoteGitRunID(target) {
				repo = a.git.worktreePath
			}
			cwd := a.git.repositories.base.cwd
			if repo != "" {
				cwd = repo
			}
			if a.git.req.runID != remoteGitRunID(target) || a.git.req.repo != repo || !samePathOrBothEmpty(a.git.req.cwd, cwd) {
				a.loadRemoteGit()
			}
		}
		return
	}
	a.loadRemoteGit()
}

func (a *App) syncRemotePanels() {
	if !a.git.open || !a.chatIsRemote(a.active()) {
		return
	}
	a.syncRemoteGitPanel()
	a.syncRemoteFilesPanel()
}

func remoteCommitUnsupportedNote(host string) string {
	name := strings.TrimSpace(host)
	if name == "" {
		name = "主机"
	}
	return name + " 上的 jijm 版本不支持提交详情，历史保持只读"
}
