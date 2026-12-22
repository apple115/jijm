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

// The remote panel adapters (spec 11.2). A chat bound to another host has no
// local project to read: its Git panel takes the same live link the chat
// uses and reads through the remote host implementation. The panel state,
// the loader and the staleness rules are the local ones; only the host behind
// them differs.

// remotePanelTarget identifies one remote panel's live source: the link it
// reads through, the chat it follows, and the project the host serves.
type remotePanelTarget struct {
	link      *remoteChatLink
	chatID    string
	projectID string
	host      string
}

// remoteGitPanel is the Git tab's remote-loader bookkeeping. The panel's own
// seq already drops replies from another target; these fields only decide
// when a read is needed and whether what is on screen came over a live link.
type remoteGitPanel struct {
	target  remotePanelTarget
	known   bool
	online  bool
	started bool // a read for target was issued while the link was online
	loaded  bool // data for target arrived over a live link
	// reposLoaded says git.repos answered for target, successfully or not;
	// reposBusy says a discovery is in flight. A target change or a reconnect
	// clears both, so the list is read once per online epoch.
	reposLoaded bool
	reposBusy   bool
}

// remoteChatProject is the active remote chat's project id, empty when the
// chat is local or has none.
func (a *App) remoteChatProject(c *chatState) string {
	if !a.chatIsRemote(c) {
		return ""
	}
	return strings.TrimSpace(c.meta.ProjectID)
}

// remoteHostName is the display name of one remote chat's host.
func remoteHostName(c *chatState) string {
	if name := strings.TrimSpace(c.meta.Host); name != "" {
		return name
	}
	return strings.TrimSpace(c.meta.HostID)
}

// remotePanelSource is the live source both remote panels read: the active
// chat's link, chat id, project and host name. It is unavailable until the
// live link exists and the chat names a project; the host resolves the
// project's path itself.
func (a *App) remotePanelSource() (remotePanelTarget, bool) {
	c := a.active()
	projectID := a.remoteChatProject(c)
	l := a.remoteChatLink()
	if c == nil || projectID == "" || l == nil {
		return remotePanelTarget{}, false
	}
	return remotePanelTarget{link: l, chatID: c.meta.ID, projectID: projectID, host: remoteHostName(c)}, true
}

// remoteGitPanelTarget is the active chat's Git source.
func (a *App) remoteGitPanelTarget() (remotePanelTarget, bool) {
	return a.remotePanelSource()
}

func remoteGitRunID(target remotePanelTarget) string {
	return "remote:" + target.projectID
}

func sameRemoteGitTarget(a, b remotePanelTarget) bool {
	return a.link == b.link && a.projectID == b.projectID
}

// loadRemoteGit starts or queues one host read for the active remote chat.
// Only the online link is used; an offline link clears the panel instead of
// keeping older rows that would read as live. Once the target is known the
// read goes through the shared loader, so a remote panel and a local one
// install their data the same way.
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

	// A cleared list (the panel closed) or one belonging to another target is
	// not a discovery for this target, even if the loaded flag survived.
	if a.git.remote.reposLoaded &&
		(a.git.repositories.base.runID != remoteGitRunID(target) || a.git.repositories.base.on != target.host) {
		a.git.remote.reposLoaded = false
		a.git.remote.reposBusy = false
	}

	// The repository list comes first: it decides which working tree the
	// status read targets, and it is read once per online target.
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
		// The effective workspace (host-observed checkout, else the saved
		// binding) is the read target; the worktree selector above it in
		// gitEffectiveRepo still wins when the person picked one.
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

// remoteGitRepositoryFor is the repository the panel's selector shows when
// its list belongs to target; empty means the host reads the project root as
// before.
func remoteGitRepositoryFor(r *gitRepositories, target remotePanelTarget) string {
	if r.base.runID != remoteGitRunID(target) || r.base.on != target.host {
		return ""
	}
	return r.selected
}

// resetRemoteGitData clears what the panel showed for another target. The
// sequence bump and the cleared request invalidate a local read that is
// still in flight: without them a reply from this machine could pass the
// target check and install into the remote panel while discovery runs.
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
	// Another target starts at the first page of history, as a local target
	// switch does; a page read for the old target carries an older seq.
	a.git.logSeq++
	a.git.logLimit = gitLogLimit
	a.git.logBusy = false
	a.git.logPending = false
	a.git.logLoading = false
	a.git.logErr = ""
	a.git.logReq = gitLogRequest{}
}

// resetRemoteGitRepositories clears the discovered list when the link or the
// target goes away. The sequence bump drops any reply already in flight, and
// the next online frame discovers again.
func (a *App) resetRemoteGitRepositories() {
	a.git.repositories = gitRepositories{seq: a.git.repositories.seq + 1}
	a.git.remote.reposLoaded = false
	a.git.remote.reposBusy = false
}

// startRemoteGitReposLoad runs one repository discovery on the host. It never
// holds a ui.Element; the result comes back as plain data through submit.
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

// applyRemoteGitReposResult installs one discovery result for the target it
// was read for. A stale reply leaves the newer target's state alone. A host
// that predates git.repos answers unsupported; the status read then falls
// back to the project root exactly as before.
func (a *App) applyRemoteGitReposResult(seq int, target remotePanelTarget, res host.ReposResult, err error) {
	r := &a.git.repositories
	if seq != r.seq {
		// A reset (the panel closed, the target changed) or a newer discovery
		// owns the list now. Release the busy flag only when no newer
		// discovery claimed it, then start the read the reset interrupted.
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
	// Keep only repositories at or under the project root, so a stray host
	// answer cannot point the panel at a parent repository.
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

// dropRemoteGitData clears the panel when the live link is gone, so nothing
// on screen claims to be the host's current state.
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

// syncRemoteGitPanel follows the active chat's link: it starts the first
// read, drops data when the link leaves, and reloads once when it returns.
// It runs on the UI loop as the panel draws; it never polls on a timer.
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
		// A dropped link and a different target both clear what is on
		// screen, including the repository list the selector shows.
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
			// The link came back: read the host again once.
			a.loadRemoteGit()
			return
		}
		if online && a.git.remote.reposLoaded {
			// A chat switch or workspace pick can change the repository or
			// worktree without changing the host target; reload for it.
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

// syncRemotePanels refreshes both host-bound panels for the active remote
// chat. Both panel views call it as they draw, so a reconnect is noticed
// once, whichever tab is visible.
func (a *App) syncRemotePanels() {
	if !a.git.open || !a.chatIsRemote(a.active()) {
		return
	}
	a.syncRemoteGitPanel()
	a.syncRemoteFilesPanel()
}

// remoteCommitUnsupportedNote is the quiet reason the history page shows when
// the host has no git.commit, so the panel keeps the older read-only list.
func remoteCommitUnsupportedNote(host string) string {
	name := strings.TrimSpace(host)
	if name == "" {
		name = "主机"
	}
	return name + " 上的 jijm 版本不支持提交详情，历史保持只读"
}
