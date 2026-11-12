package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"jijm/internal/remote"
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

// startRemoteFilesLoad runs one files.list or files.read on the link. It
// never holds a ui.Element; the result comes back as plain data through
// submit, with the panel's usual single-flight and pending rules.
func (a *App) startRemoteFilesLoad() {
	if !a.git.open || a.files.busy {
		return
	}
	req := a.files.req
	target, ok := a.remoteFilesPanelTarget()
	if !ok || target.link.State() != remoteChatOnline || remoteFilesTarget(target) != req.target {
		a.files.pending = nil
		a.files.loading = false
		return
	}
	a.files.busy = true
	a.files.pending = nil
	a.files.remote.started = true
	link, projectID := target.link, target.projectID
	dir, file := req.dir, req.file
	seq := req.seq

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
		defer cancel()
		data := fetchRemoteFiles(ctx, link, projectID, req.target, dir, file)
		a.submit(func() {
			a.files.busy = false
			a.applyRemoteFilesResult(seq, target, data)
			if next := a.files.pending; next != nil {
				a.files.pending = nil
				a.files.req = *next
				a.startFilesLoad()
			}
		})
	}()
}

// applyRemoteFilesResult installs a listing or preview only for the target
// it was read for and only while the link is online.
func (a *App) applyRemoteFilesResult(seq int, target remotePanelTarget, data filesData) {
	if seq != a.files.seq {
		return
	}
	current, ok := a.remoteFilesPanelTarget()
	if !ok || current != target || target.link.State() != remoteChatOnline {
		a.files.loading = false
		return
	}
	a.files.remote.loaded = true
	a.applyFilesResult(seq, data)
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

// fetchRemoteFiles reads one directory or one file through the link. Every
// path is project-relative and slash-separated; the host never sees a local
// absolute path.
func fetchRemoteFiles(ctx context.Context, link *remoteChatLink, projectID string, target filesTarget, dir, file string) filesData {
	if file != "" {
		path, ok := remoteFilePath(target.root, file)
		if !ok {
			return filesData{file: file, err: "路径不在项目内"}
		}
		var res remote.FilesReadResult
		if err := link.Call(ctx, "files.read", map[string]any{
			"project_id": projectID,
			"path":       path,
		}, &res); err != nil {
			// A path that turns out to be a directory browses it, like the
			// local flow's read-then-list fallback.
			var protocolErr *remote.ProtocolError
			if errors.As(err, &protocolErr) && protocolErr.Code == remote.ErrorCodeFileNotRegular {
				return filesData{file: file, kind: filesKindDir}
			}
			return filesData{file: file, err: err.Error()}
		}
		return filesData{
			file:      file,
			text:      res.Text,
			size:      int(res.Size),
			binary:    res.Binary,
			truncated: res.Truncated,
		}
	}
	wireDir, ok := remoteFilePath(target.root, dir)
	if !ok {
		return filesData{dir: dir, err: "路径不在项目内"}
	}
	var res remote.FilesListResult
	if err := link.Call(ctx, "files.list", map[string]any{
		"project_id": projectID,
		"dir":        wireDir,
	}, &res); err != nil {
		return filesData{dir: dir, err: err.Error()}
	}
	entries := make([]pathEntry, 0, len(res.Entries))
	for _, entry := range res.Entries {
		entries = append(entries, pathEntry{Name: entry.Name, Dir: entry.Dir})
	}
	return filesData{dir: dir, entries: entries}
}

// remoteFilePath maps one Files-tab path back to the project-relative path
// the host expects: the root is the empty dir, and anything outside the root
// is refused rather than sent.
func remoteFilePath(root, path string) (string, bool) {
	root = filepath.Clean(root)
	path = filepath.Clean(path)
	if root == "" || path == "" {
		return "", false
	}
	if filepath.IsAbs(path) {
		return "", false
	}
	if path == root {
		return "", true
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}
