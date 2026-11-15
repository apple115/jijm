package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/remote"
)

// The remote panel adapters (spec 11.2). A chat bound to another host has no
// local project to read: its Git and Files panels take the same live link
// the chat uses, ask the host for the project's data, and install it in the
// existing panel state. The host resolves the project path on its own
// machine, so nothing here ever joins a local path.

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
	// busy and pending are separate from the local loader's: the two never
	// share a connection, and a local reply must not release a remote slot.
	busy    bool
	pending bool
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

// remoteGitPanelTarget is the active chat's Git source. It is unavailable
// until the live link exists and the chat names a project; the host resolves
// the project's path itself.
func (a *App) remoteGitPanelTarget() (remotePanelTarget, bool) {
	c := a.active()
	projectID := a.remoteChatProject(c)
	l := a.remoteChatLink()
	if c == nil || projectID == "" || l == nil {
		return remotePanelTarget{}, false
	}
	return remotePanelTarget{link: l, chatID: c.meta.ID, projectID: projectID, host: remoteHostName(c)}, true
}

// remoteGitRunID is the panel request's target id for one remote chat. The
// local loader compares it like a run id, so a refresh of the same remote
// chat keeps its data on screen while another chat starts clean.
func remoteGitRunID(target remotePanelTarget) string {
	return "remote:" + target.chatID + "\x00" + target.projectID
}

// remoteGitReadOnly reports whether the Git tab belongs to another host.
// The host protocol exposes status, diffs and commit patches but no write
// RPC in this version, so every write path refuses here and the panel hides
// what it cannot honour.
func (a *App) remoteGitReadOnly() bool {
	return a.git.open && a.chatIsRemote(a.active())
}

// remoteReadOnlyBadge is the panels' one read-only mark: a lock and a short
// reason, so a remote tab never looks editable.
func (a *App) remoteReadOnlyBadge(c *ui.Context, label, reason string) {
	t := c.Theme()
	ui.Row(c).AlignItems(ui.Center).Gap(4).Shrink(0).Height(24).Padding(0, 7).
		Radius(6).BorderWidth(0.5).BorderColor(t.Border).Label(label).Tooltip(reason).
		Children(func() {
			ui.Icon(c, iconLock).FontSize(10).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, "远端只读").FontSize(11).TextColor(t.TextMuted).SingleLine().Shrink(0)
		})
}

// loadRemoteGit starts or queues one host read for the active remote chat.
// Only the online link is used; an offline link clears the panel instead of
// keeping older rows that would read as live.
func (a *App) loadRemoteGit() {
	target, ok := a.remoteGitPanelTarget()
	if !ok {
		a.git.remote = remoteGitPanel{}
		a.dropRemoteGitData()
		return
	}
	if !a.git.remote.known || a.git.remote.target != target {
		// Another chat or project has nothing in common with this one.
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
	cwd := a.git.repositories.base.cwd
	if repo != "" {
		cwd = repo
	}
	a.git.seq++
	a.git.loading = true
	a.git.pending = false
	a.git.req = gitRequest{runID: remoteGitRunID(target), on: target.host, cwd: cwd, repo: repo}
	if a.git.remote.busy {
		a.git.remote.pending = true
		return
	}
	a.startRemoteGitLoad()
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

// resetRemoteGitData clears what the panel showed for another target.
func (a *App) resetRemoteGitData() {
	a.git.data = gitData{}
	a.git.selectedPath = ""
	a.git.selectedRow = -1
	a.git.selectedCommit = git.Commit{}
	a.git.allChanges = false
	a.git.commitNote = ""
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

// startRemoteGitReposLoad runs one git.repos on the link. It never holds a
// ui.Element; the result comes back as plain data through submit.
func (a *App) startRemoteGitReposLoad() {
	if !a.git.open || a.git.remote.reposBusy {
		return
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok || target != a.git.remote.target || target.link.State() != remoteChatOnline {
		a.git.loading = false
		return
	}
	seq := a.git.repositories.seq
	a.git.repositories.loading = true
	a.git.repositories.err = ""
	a.git.remote.reposBusy = true
	a.git.remote.started = true
	link, projectID := target.link, target.projectID

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		var res remote.GitReposResult
		err := link.Call(ctx, "git.repos", map[string]any{"project_id": projectID}, &res)
		a.submit(func() { a.applyRemoteGitReposResult(seq, target, res, err) })
	}()
}

// applyRemoteGitReposResult installs one discovery result for the target it
// was read for. A stale reply leaves the newer target's state alone. A host
// that predates git.repos answers unsupported; the status read then falls
// back to the project root exactly as before.
func (a *App) applyRemoteGitReposResult(seq int, target remotePanelTarget, res remote.GitReposResult, err error) {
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
	if !ok || current != target || target.link.State() != remoteChatOnline {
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
	a.loadRemoteGit()
}

// startRemoteGitLoad runs one git.status on the link. It never holds a
// ui.Element; the result comes back as plain data through submit.
func (a *App) startRemoteGitLoad() {
	if !a.git.open || a.git.remote.busy {
		return
	}
	target, ok := a.remoteGitPanelTarget()
	if !ok || target != a.git.remote.target || target.link.State() != remoteChatOnline {
		a.git.remote.pending = false
		a.git.loading = false
		return
	}
	seq := a.git.seq
	link, projectID := target.link, target.projectID
	repo := a.git.req.repo
	params := map[string]any{
		"project_id": projectID,
		"limit":      a.currentLogLimit(),
	}
	if repo != "" {
		params["repo"] = repo
	}
	a.git.remote.busy = true
	a.git.remote.pending = false
	a.git.remote.started = true

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		var res remote.GitStatusResult
		err := link.Call(ctx, "git.status", params, &res)
		data := remoteGitData(res, err)
		a.submit(func() {
			a.git.remote.busy = false
			a.applyRemoteGitResult(seq, target, data)
			if a.git.remote.pending {
				a.git.remote.pending = false
				a.startRemoteGitLoad()
			}
		})
	}()
}

// applyRemoteGitResult installs a host status only for the target it was
// read for and only while that link is still online. Another chat, a closed
// panel or a dropped connection never reaches the panel's data.
func (a *App) applyRemoteGitResult(seq int, target remotePanelTarget, data gitData) {
	if seq != a.git.seq {
		return
	}
	current, ok := a.remoteGitPanelTarget()
	if !ok || current != target || target.link.State() != remoteChatOnline {
		a.git.loading = false
		return
	}
	a.git.remote.loaded = true
	a.applyGitResult(seq, data)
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
	if !a.git.open || !a.chatIsRemote(a.active()) {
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
	same := a.git.remote.known && a.git.remote.target == target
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

// loadRemoteGitDiff starts or queues one git.diff for the selected status
// entry. The local selection rules already cleared the commit and whole-tree
// choices, so this is the panel's one patch.
func (a *App) loadRemoteGitDiff() {
	target, ok := a.remoteGitPanelTarget()
	if !ok || target.link.State() != remoteChatOnline {
		a.clearGitDiff()
		return
	}
	entry, ok := a.selectedGitEntry()
	if !ok {
		a.clearGitDiff()
		return
	}
	a.git.diffSeq++
	a.git.diff = git.FileDiff{}
	a.git.commitDiff = git.Diff{}
	a.git.diffErr = ""
	a.git.commitNote = ""
	a.git.sections = nil
	a.git.diffLoading = true
	a.git.diffReq = gitDiffRequest{
		seq:   a.git.diffSeq,
		runID: remoteGitRunID(target),
		on:    target.host,
		repo:  remoteGitRepositoryFor(&a.git.repositories, target),
		entry: entry,
	}
	if a.git.diffBusy {
		a.git.diffPending = true
		return
	}
	a.startRemoteGitDiffLoad()
}

// startRemoteGitDiffLoad runs one git.diff or git.commit on the link. It
// never holds a ui.Element; the result comes back as plain data through
// submit.
func (a *App) startRemoteGitDiffLoad() {
	if !a.git.open || a.git.diffBusy {
		return
	}
	req := a.git.diffReq
	target, ok := a.remoteGitPanelTarget()
	if !ok || target.link.State() != remoteChatOnline ||
		req.runID != remoteGitRunID(target) || (req.entry.Path == "" && req.commit == "") {
		a.git.diffPending = false
		a.git.diffLoading = false
		return
	}
	seq := req.seq
	link, projectID, repo := target.link, target.projectID, req.repo
	a.git.diffBusy = true
	a.git.diffPending = false

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		if req.commit != "" {
			// The patch read follows the local one: same repository target and
			// the same context height the panel's menu holds.
			params := map[string]any{
				"project_id": projectID,
				"hash":       req.commit,
				"context":    req.context,
			}
			if repo != "" {
				params["repo"] = repo
			}
			var res remote.GitCommitResult
			err := link.Call(ctx, "git.commit", params, &res)
			diff, errText, unsupported := remoteCommitDiff(res, err)
			a.submit(func() {
				a.git.diffBusy = false
				a.applyRemoteGitCommitResult(seq, target, diff, errText, unsupported)
				if a.git.diffPending {
					a.git.diffPending = false
					a.startRemoteGitDiffLoad()
				}
			})
			return
		}
		entry := req.entry
		params := map[string]any{
			"project_id": projectID,
			"entry": remote.GitEntry{
				X: entry.X, Y: entry.Y, Path: entry.Path, Orig: entry.Orig,
			},
		}
		if repo != "" {
			params["repo"] = repo
		}
		var res remote.GitFileDiffResult
		err := link.Call(ctx, "git.diff", params, &res)
		diff, errText := remoteFileDiff(res, entry, err)
		a.submit(func() {
			a.git.diffBusy = false
			a.applyRemoteGitDiffResult(seq, target, diff, errText)
			if a.git.diffPending {
				a.git.diffPending = false
				a.startRemoteGitDiffLoad()
			}
		})
	}()
}

// applyRemoteGitDiffResult installs a patch only for the target and
// selection it was read for, and only while the link is online.
func (a *App) applyRemoteGitDiffResult(seq int, target remotePanelTarget, diff git.FileDiff, errText string) {
	if seq != a.git.diffSeq {
		return
	}
	current, ok := a.remoteGitPanelTarget()
	if !ok || current != target || target.link.State() != remoteChatOnline {
		a.git.diffLoading = false
		return
	}
	a.applyGitDiffResult(seq, diff, errText)
}

// applyRemoteGitCommitResult installs a commit patch only for the target and
// selection it was read for. A host that predates git.commit answers
// unsupported: the commit is deselected again and the history page states,
// quietly, why the rows stay a read-only list.
func (a *App) applyRemoteGitCommitResult(seq int, target remotePanelTarget, diff git.Diff, errText string, unsupported bool) {
	if seq != a.git.diffSeq {
		return
	}
	current, ok := a.remoteGitPanelTarget()
	if !ok || current != target || target.link.State() != remoteChatOnline {
		a.git.diffLoading = false
		return
	}
	if unsupported {
		a.git.selectedCommit = git.Commit{}
		a.git.selectedCommitRow = -1
		a.git.commitDiff = git.Diff{}
		a.git.diffErr = ""
		a.git.diffLoading = false
		a.git.sections = nil
		a.git.commitNote = remoteCommitUnsupportedNote(target.host)
		return
	}
	a.git.commitNote = ""
	a.applyGitCommitResult(seq, diff, errText)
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

// remoteCommitDiff maps one git.commit result into the panel's commit patch.
// The wire's error text is kept as the patch's failure, like git's stderr. An
// unsupported reply is reported separately so the panel can stay read-only
// without showing an error banner.
func remoteCommitDiff(res remote.GitCommitResult, err error) (git.Diff, string, bool) {
	if err != nil {
		var protocolErr *remote.ProtocolError
		if errors.As(err, &protocolErr) && protocolErr.Code == "unsupported" {
			return git.Diff{}, "", true
		}
		return git.Diff{}, err.Error(), false
	}
	return git.Diff{
		Text: res.Patch.Text, Truncated: res.Patch.Truncated, Note: res.Patch.Note,
	}, res.Error, false
}

// remoteFileDiff maps one git.diff result into the panel's file diff. The
// wire's error text is kept as the patch's failure, like git's stderr.
func remoteFileDiff(res remote.GitFileDiffResult, entry git.Entry, err error) (git.FileDiff, string) {
	if err != nil {
		return git.FileDiff{}, err.Error()
	}
	path := res.Path
	if path == "" {
		path = entry.Path
	}
	return git.FileDiff{
		Path:      path,
		Untracked: res.Untracked,
		Staged: git.Diff{
			Text: res.Staged.Text, Truncated: res.Staged.Truncated, Note: res.Staged.Note,
		},
		Work: git.Diff{
			Text: res.Work.Text, Truncated: res.Work.Truncated, Note: res.Work.Note,
		},
	}, res.Error
}

// remoteGitData maps one git.status result into the panel's existing data.
// Worktrees and Branches have no RPC in this version and stay empty.
func remoteGitData(res remote.GitStatusResult, err error) gitData {
	if err != nil {
		return gitData{Err: err.Error()}
	}
	data := gitData{
		Status: git.Status{
			Branch:       res.Branch,
			Upstream:     res.Upstream,
			UpstreamGone: res.UpstreamGone,
			Detached:     res.Detached,
			NoCommits:    res.NoCommits,
			Ahead:        res.Ahead,
			Behind:       res.Behind,
			Changed:      res.Changed,
			Untracked:    res.Untracked,
			Truncated:    res.Truncated,
		},
		Stat: git.Diff{Text: res.Stat.Text, Truncated: res.Stat.Truncated, Note: res.Stat.Note},
		Err:  res.Error,
	}
	for _, entry := range res.Entries {
		data.Status.Entries = append(data.Status.Entries, git.Entry{
			X: entry.X, Y: entry.Y, Path: entry.Path, Orig: entry.Orig,
		})
	}
	for _, commit := range res.Log {
		data.Log.Commits = append(data.Log.Commits, git.Commit{
			Hash:    commit.Hash,
			Short:   commit.Short,
			Subject: commit.Subject,
			Author:  commit.Author,
			// The wire carries Unix milliseconds; the panel's commits are
			// Unix seconds.
			Time: commit.TimeMS / 1000,
		})
	}
	return data
}
