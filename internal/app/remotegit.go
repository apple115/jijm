package app

import (
	"context"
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
// The host protocol exposes status and diffs but no write RPC in this
// version, so every write path refuses here and the panel hides what it
// cannot honour.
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
		a.git.data = gitData{}
		a.git.selectedPath = ""
		a.git.selectedRow = -1
		a.git.selectedCommit = git.Commit{}
		a.git.allChanges = false
		a.clearGitDiff()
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

	a.git.seq++
	a.git.loading = true
	a.git.pending = false
	a.git.req = gitRequest{runID: remoteGitRunID(target), on: target.host}
	if a.git.remote.busy {
		a.git.remote.pending = true
		return
	}
	a.startRemoteGitLoad()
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
	a.git.remote.busy = true
	a.git.remote.pending = false
	a.git.remote.started = true

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		var res remote.GitStatusResult
		err := link.Call(ctx, "git.status", map[string]any{"project_id": projectID}, &res)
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
	a.clearGitDiff()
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
		if same && (a.git.remote.loaded || a.git.loading) {
			a.dropRemoteGitData()
		}
		a.git.remote.started = false
		a.git.remote.loaded = false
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
	a.git.sections = nil
	a.git.diffLoading = true
	a.git.diffReq = gitDiffRequest{
		seq:   a.git.diffSeq,
		runID: remoteGitRunID(target),
		on:    target.host,
		entry: entry,
	}
	if a.git.diffBusy {
		a.git.diffPending = true
		return
	}
	a.startRemoteGitDiffLoad()
}

// startRemoteGitDiffLoad runs one git.diff on the link. It never holds a
// ui.Element; the result comes back as plain data through submit.
func (a *App) startRemoteGitDiffLoad() {
	if !a.git.open || a.git.diffBusy {
		return
	}
	req := a.git.diffReq
	target, ok := a.remoteGitPanelTarget()
	if !ok || target.link.State() != remoteChatOnline ||
		req.runID != remoteGitRunID(target) || req.entry.Path == "" {
		a.git.diffPending = false
		a.git.diffLoading = false
		return
	}
	seq := req.seq
	link, projectID, entry := target.link, target.projectID, req.entry
	a.git.diffBusy = true
	a.git.diffPending = false

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitLoadTimeout)
		defer cancel()
		var res remote.GitFileDiffResult
		err := link.Call(ctx, "git.diff", map[string]any{
			"project_id": projectID,
			"entry": remote.GitEntry{
				X: entry.X, Y: entry.Y, Path: entry.Path, Orig: entry.Orig,
			},
		}, &res)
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
