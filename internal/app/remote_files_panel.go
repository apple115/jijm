package app

import (
	"path/filepath"
	"strings"
)

const remoteFilesRoot = "项目"

type remoteFilesPanel struct {
	target  remotePanelTarget
	known   bool
	online  bool
	started bool
	loaded  bool
}

func (a *App) remoteFilesPanelTarget() (remotePanelTarget, bool) {
	return a.remotePanelSource()
}

func remoteFilesTarget(t remotePanelTarget) filesTarget {
	return filesTarget{
		Key:  "remote:" + t.chatID + "\x00" + t.projectID,
		On:   t.host,
		Root: remoteFilesRoot,
	}
}

func isRemoteFilesTarget(target filesTarget) bool {
	return strings.HasPrefix(target.Key, "remote:")
}

func (a *App) remoteFilesActive() bool {
	return a.chatIsRemote(a.active())
}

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
		(a.files.req.dir != "" && filepath.Clean(a.files.req.dir) != filepath.Clean(panelTarget.Root))) {

		a.files.remote.started = true
		if same && !wasOnline {
			a.retryRemoteFiles(panelTarget)
		}
		return
	}
	if same && a.files.remote.started && a.files.req.target == panelTarget {
		if !wasOnline {

			a.retryRemoteFiles(panelTarget)
		}
		return
	}
	a.beginFilesRequest(panelTarget, panelTarget.Root, "")
}

func (a *App) retryRemoteFiles(target filesTarget) {
	if a.files.req.target == target && (a.files.req.dir != "" || a.files.req.file != "") {
		a.retryFiles()
		return
	}
	a.beginFilesRequest(target, target.Root, "")
}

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
