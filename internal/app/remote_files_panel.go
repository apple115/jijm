package app

import (
	"path/filepath"
	"strings"
)

// remoteFilesRoot is the Files tab's name for the host project's root. Panel
// paths stay rooted at it and every wire path is derived by stripping it, so
// a local absolute path can never be sent and browsing cannot leave the
// project.
const remoteFilesRoot = "项目"

// remoteFilesPanel is the Files tab's remote-loader bookkeeping. The panel's
// own busy/pending/seq machinery still does the single-flight work; these
// fields decide when a read is needed and whether the listing on screen came
// over a live link.
type remoteFilesPanel struct {
	target  remotePanelTarget
	known   bool
	online  bool
	started bool
	loaded  bool
}

// remoteFilesPanelTarget is the active remote chat's Files source, the same
// link and project its Git panel reads.
func (a *App) remoteFilesPanelTarget() (remotePanelTarget, bool) {
	c := a.active()
	projectID := a.remoteChatProject(c)
	l := a.remoteChatLink()
	if c == nil || projectID == "" || l == nil {
		return remotePanelTarget{}, false
	}
	return remotePanelTarget{link: l, chatID: c.meta.ID, projectID: projectID, host: remoteHostName(c)}, true
}

// remoteFilesTarget is the Files panel target one remote source browses.
func remoteFilesTarget(t remotePanelTarget) filesTarget {
	return filesTarget{
		key:  "remote:" + t.chatID + "\x00" + t.projectID,
		on:   t.host,
		root: remoteFilesRoot,
	}
}

// isRemoteFilesTarget reports whether target is one remote project's root.
func isRemoteFilesTarget(target filesTarget) bool {
	return strings.HasPrefix(target.key, "remote:")
}

// remoteFilesActive reports that the active chat's Files tab belongs to
// another host.
func (a *App) remoteFilesActive() bool {
	return a.chatIsRemote(a.active())
}

// loadRemoteFiles starts the host project's root listing for the active
// remote chat. An offline link clears the panel instead of keeping older
// rows that would read as live.
func (a *App) loadRemoteFiles() {
	target, ok := a.remoteFilesPanelTarget()
	if !ok {
		a.files.remote = remoteFilesPanel{}
		a.resetFiles()
		return
	}
	a.files.remote.target = target
	a.files.remote.known = true
	a.files.remote.online = target.link.State() == remoteChatOnline
	if !a.files.remote.online {
		a.dropRemoteFiles()
		return
	}
	a.beginFilesRequest(remoteFilesTarget(target), remoteFilesRoot, "")
}

// syncRemoteFilesPanel follows the active chat's link: it starts the first
// read, drops data when the link leaves, and reloads once when it returns.
// It runs on the UI loop as the panel draws; it never polls on a timer.
func (a *App) syncRemoteFilesPanel() {
	if !a.git.open || !a.chatIsRemote(a.active()) {
		return
	}
	target, ok := a.remoteFilesPanelTarget()
	if !ok {
		if a.files.remote.known || a.files.remote.started {
			a.files.remote = remoteFilesPanel{}
			a.dropRemoteFiles()
		}
		return
	}
	panelTarget := remoteFilesTarget(target)
	online := target.link.State() == remoteChatOnline
	same := a.files.remote.known && a.files.remote.target == target
	wasOnline := a.files.remote.known && a.files.remote.online
	a.files.remote.target, a.files.remote.known, a.files.remote.online = target, true, online
	if !online {
		if same && (a.files.remote.loaded || a.files.loading) {
			a.dropRemoteFiles()
		}
		a.files.remote.started = false
		a.files.remote.loaded = false
		return
	}
	if a.files.req.target == panelTarget && (a.files.req.file != "" ||
		(a.files.req.dir != "" && filepath.Clean(a.files.req.dir) != filepath.Clean(panelTarget.root))) {
		// A chat link asked for one file or directory; the panel's first
		// draw must not replace it with the project root. After a drop the
		// same request is retried once the link is back.
		a.files.remote.started = true
		if same && !wasOnline {
			a.retryRemoteFiles(panelTarget)
		}
		return
	}
	if same && a.files.remote.started && a.files.req.target == panelTarget {
		if !wasOnline {
			// The link came back: reload what the panel was showing.
			a.retryRemoteFiles(panelTarget)
		}
		return
	}
	a.beginFilesRequest(panelTarget, panelTarget.root, "")
}

// retryRemoteFiles repeats the last request when it belongs to target, and
// starts at the project root otherwise.
func (a *App) retryRemoteFiles(target filesTarget) {
	if a.files.req.target == target && (a.files.req.dir != "" || a.files.req.file != "") {
		a.retryFiles()
		return
	}
	a.beginFilesRequest(target, target.root, "")
}

// dropRemoteFiles clears the panel when the live link is gone, so nothing on
// screen claims to be the host's current listing.
func (a *App) dropRemoteFiles() {
	a.files.remote.started = false
	a.files.remote.loaded = false
	a.files.seq++
	a.files.loading = false
	a.files.pending = nil
	a.files.data = filesData{}
	a.files.navigation = filesData{}
	a.files.rows = nil
	a.files.workspace.document = filesDocument{}
	a.files.selected = -1
}
