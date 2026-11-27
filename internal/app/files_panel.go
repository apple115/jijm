package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/host"
)

const (
	// filesPreviewLimit is how much of a text file the panel renders. The
	// rest is dropped and the header marks the preview truncated.
	filesPreviewLimit = 512 * 1024
	filesTimeout      = 20 * time.Second

	// filesKindDir marks a file operation result that found a directory. The
	// panel lists it instead of showing a file error.
	filesKindDir = "dir"
)

// gitFileBinding ties the Files panel to the Git panel's target while a
// change row opened a file. It is parallel to a chat link but never claims
// to be one: it names only the machine and directory, and it goes stale
// when the Git panel moves to another target.
type gitFileBinding struct {
	on   string
	root string
}

// filesTarget is the target a Git-opened file browses: the Git target's
// worktree root on the same machine.
func (b gitFileBinding) filesTarget() filesTarget {
	return filesTarget{Key: "git:" + b.on + "\x00" + b.root, On: b.on, Root: b.root}
}

// gitFileBindingValid reports whether the Git panel still points at the
// machine and worktree the binding was opened from. A nil binding is
// always valid, as a nil chat link is.
func (a *App) gitFileBindingValid(b *gitFileBinding) bool {
	if b == nil {
		return true
	}
	target, ok := a.gitTarget()
	return ok && b.on == target.on && samePath(b.root, target.cwd)
}

// filesRequest is one in-flight or pending read. file == "" lists dir;
// otherwise it reads file.
type filesRequest struct {
	seq    int
	target filesTarget
	dir    string
	file   string
	// dirHint marks an explicit trailing-slash directory. The machine runner
	// verifies it with stat before the panel lists it; a file must fail with
	// "路径不是目录" rather than being read.
	dirHint bool
	line    int
	anchor  string
	link    *chatFileBinding
	// git is the Git panel's binding when the request came from a change
	// row. It is separate from link: a Git-opened file is not a chat link.
	git  *gitFileBinding
	diff *chatFileDiffRequest

	// linkRef is the chat reference as written when it was relative. A
	// missing exact path may be resolved by a bounded suffix search inside
	// the chat's root; an empty value never searches. fallbackDone marks a
	// request that already came from that search, so a second miss reports
	// normally instead of searching again.
	linkRef      string
	fallbackDone bool
	// notice is a one-line explanation installed with this navigation.
	notice string
}

// filesData is one listing or preview. err keeps the failure text so the
// panel can offer a retry.
type filesData struct {
	dir       string
	entries   []pathEntry
	file      string
	text      string
	binary    bool
	truncated bool
	size      int
	err       string
	kind      string
	revision  string
	diff      *chatFileDiffData

	// filesDataViewState holds image, the decoded picture of an image file.
	// imageErr explains why it could not be decoded, so the placeholder can say that much.
	filesDataViewState
	imageErr string

	// fallback is a chat link's suffix search when the exact path was
	// missing. One hit opens; several become search results.
	fallback *filesFallback
	// notice explains a resolved fallback above the page.
	notice string
}

// filesPanelState is the Files tab's plain data. It lives on the UI
// thread; a background read hands its result back through submit. Only
// one request is in flight at a time.
type filesPanelState struct {
	loading bool
	busy    bool
	pending *filesRequest
	seq     int
	req     filesRequest
	data    filesData

	// filesPanelViewState holds list, the Files list's place and choice.
	// selected is the row it chose, -1 for none.
	filesPanelViewState
	selected int
	// scrollTop asks the next frame to show the listing from its first
	// row, which a new directory starts with.
	scrollTop bool
	// builtRows counts the rows the List built in the last frame. It is a
	// test seam: the panel builds only the rows in view, so a huge
	// directory must not build every entry.
	builtRows int
	// rows caches the List's rows for this listing, and rowsSeq is the
	// request's seq, so a frame does not join every child path again.
	rows    []filesListRow
	rowsSeq int

	// gitFile is the worktree a change row opened, while the Git panel
	// still points at it. It resolves filesTarget before the selection,
	// like a chat link resolves its own target, and is cleared by a Git
	// target change, the user's next Files target, or a reset.
	gitFile *gitFileBinding

	workspace  filesWorkspace
	navigation filesData

	// notice explains the last chat-link fallback above the page. The next
	// navigation without a notice clears it.
	notice string

	// rpc is a test seam. Production leaves it nil and uses a.hc.
	rpc filesRPC

	// remote is the remote-chat loader's bookkeeping. It lives beside the
	// local fields because the panel shows one target at a time.
	remote remoteFilesPanel
}

// filesTarget binds the panel to the selected run first, because a run's
// cwd is where its worker lives; a project is the fallback.
func (a *App) filesTarget() (filesTarget, bool) {
	if next := a.files.workspace.next; next != nil {
		if next.link != nil && a.chatFileBindingValid(next.link) {
			return next.target, true
		}
		if next.git != nil && a.gitFileBindingValid(next.git) {
			return next.target, true
		}
	}
	if link := a.files.req.link; link != nil && a.chatFileBindingValid(link) {
		return link.target, true
	}
	if g := a.files.gitFile; g != nil && a.gitFileBindingValid(g) {
		return g.filesTarget(), true
	}
	if c := a.active(); c != nil && c.meta.LayerFSProject != "" && !a.chatIsRemote(c) {
		return filesTarget{Key: "chat:" + c.meta.ID, Root: c.layerFSCwd}, c.layerFSCwd != ""
	}
	if r, ok := a.selected(); ok {
		if root := strings.TrimSpace(r.Cwd); root != "" {
			return filesTarget{Key: "run:" + r.ID, On: r.Host, Root: filepath.Clean(root)}, true
		}
	}
	if p, ok := a.selectedProject(); ok {
		if root := strings.TrimSpace(p.Path); root != "" {
			return filesTarget{
				Key:  "project:" + p.ID,
				On:   p.Machine,
				Root: filepath.Clean(root),
			}, true
		}
	}
	return filesTarget{}, false
}

// filesCanWrite is the capability gate every Files write entry point asks.
// The local host writes; this version's remote host cannot, so a remote tab
// can never save into a file on this machine.
func (a *App) filesCanWrite() bool {
	if !isRemoteFilesTarget(a.files.req.target) {
		return true
	}
	source, ok := a.filesSourceFor(a.files.req.target)
	if !ok {
		return false
	}
	return source.files.CanWrite()
}

func (a *App) filesClient() filesRPC {
	if a.files.rpc != nil {
		return a.files.rpc
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

// syncFilesPanel reloads when the selection, machine or root changes.
// refresh calls it after selection settles.
func (a *App) syncFilesPanel() {
	a.ensureFilesLoaded()
}

// ensureFilesLoaded starts a root listing unless the panel already has a
// request for this target. A closed panel does nothing.
func (a *App) ensureFilesLoaded() {
	if !a.git.open {
		return
	}
	// A remote chat's Files tab follows the live link; it has no local
	// target to compare against.
	if a.chatIsRemote(a.active()) {
		a.syncRemoteFilesPanel()
		return
	}
	if next := a.files.workspace.next; next != nil && next.link != nil {
		if a.chatFileBindingValid(next.link) {
			return
		}
		a.files.workspace.next = nil
	}
	if next := a.files.workspace.next; next != nil && next.git != nil {
		if a.gitFileBindingValid(next.git) {
			return
		}
		a.files.workspace.next = nil
	}
	// A Git target change drops the worktree binding; the panel then falls
	// back to the selected run or project and loads that root below.
	if g := a.files.gitFile; g != nil && !a.gitFileBindingValid(g) {
		a.files.gitFile = nil
	}
	target, ok := a.filesTarget()
	if !ok {
		if a.files.req.target.Key != "" {
			a.resetFiles()
		}
		return
	}
	if a.files.req.target != target {
		a.loadFiles()
	}
}

// loadFiles lists the target's root and forgets the previous run's view.
func (a *App) loadFiles() {
	// Files of a remote chat are the host's; a local read would show this
	// machine's path instead.
	if a.chatIsRemote(a.active()) {
		a.loadRemoteFiles()
		return
	}
	target, ok := a.filesTarget()
	if !ok {
		a.resetFiles()
		return
	}
	a.beginFilesRequest(target, target.Root, "")
}

// beginFilesRequest invalidates older results and either starts the read
// or queues it behind the one in flight.
func (a *App) beginFilesRequest(target filesTarget, dir, file string) {
	a.beginFilesRequestAt(target, dir, file, 0)
}

// beginFilesRequestAt is beginFilesRequest with the line a chat link
// asked to land on.
func (a *App) beginFilesRequestAt(target filesTarget, dir, file string, line int) {
	req := filesRequest{target: target, dir: dir, file: file, line: line}
	if target == a.files.req.target && a.chatFileBindingValid(a.files.req.link) {
		req.link = a.files.req.link
	}
	req.git = a.filesGitBinding(target)
	a.beginFilesNavigation(req)
}

// filesGitBinding is the Git binding a navigation at target keeps: only a
// binding the panel still follows, and only when the navigation stays on
// its worktree root.
func (a *App) filesGitBinding(target filesTarget) *gitFileBinding {
	if g := a.files.gitFile; g != nil && a.gitFileBindingValid(g) && target == g.filesTarget() {
		return g
	}
	return nil
}

// filesRequestValid reports whether every binding a request carries still
// names its target, so a reply from an abandoned chat or Git target is
// dropped. Nil bindings are always valid.
func (a *App) filesRequestValid(req filesRequest) bool {
	if isRemoteFilesTarget(req.target) {
		target, ok := a.remoteFilesPanelTarget()
		return ok && target.link.State() == remoteChatOnline &&
			remoteFilesTarget(target) == req.target
	}
	return a.chatFileBindingValid(req.link) && a.gitFileBindingValid(req.git)
}

func (a *App) beginFilesNavigation(req filesRequest) {
	if !a.filesRequestValid(req) {
		return
	}
	// A chat link or a target outside the bound worktree is another Files
	// target: the Git binding belonged to the one being left.
	switch {
	case req.link != nil:
		a.files.gitFile = nil
	case req.git == nil:
		if g := a.files.gitFile; g != nil && req.target != g.filesTarget() {
			a.files.gitFile = nil
		}
	}
	target, dir, file := req.target, req.dir, req.file
	if a.files.workspace.dirty() || a.files.workspace.saving {
		a.files.workspace.next = &req
		return
	}
	a.files.notice = req.notice
	// Browsing a directory or opening a file leaves the search page for
	// the page the request names, and drops a search still in flight.
	a.files.workspace.searchSeq++
	a.files.workspace.searched, a.files.workspace.searching = false, false
	if a.files.req.target != target {
		a.files.navigation = filesData{}
		a.files.workspace.hits = nil
		a.files.workspace.limited, a.files.workspace.skipped = false, 0
		a.files.workspace.selected, a.files.workspace.resultRow = -1, -1
		a.files.workspace.query = ""
	}
	a.files.workspace.document = filesDocument{}
	// A new document starts in its default view: a line request shows the
	// source so the jump lands, everything else shows Markdown rendered.
	a.files.workspace.markdownSource = req.line > 0
	if req.line == 0 && req.anchor != "" {
		a.files.workspace.markdownAnchor = req.anchor
		a.files.workspace.markdownAnchorVersion++
	} else {
		a.files.workspace.markdownAnchor, a.files.workspace.markdownAnchorVersion = "", 0
	}
	a.files.workspace.saveErr = ""
	a.files.workspace.next = nil
	// A new listing—another target or directory, or back from a file—
	// starts at the top with nothing chosen. A refresh of the same
	// listing keeps its place and its choice.
	if a.files.req.target != target || a.files.req.dir != dir || a.files.req.file != "" {
		a.files.selected = -1
		a.files.scrollTop = true
	}
	a.files.seq++
	a.files.loading = true
	// Keep the previous listing while the next one is in flight, so a slow
	// remote read does not empty the panel. Another target has nothing in
	// common with this one and is cleared.
	if a.files.req.target != target {
		a.files.data = filesData{}
	}
	req.seq = a.files.seq
	a.files.req = req
	a.files.workspace.jumpPath, a.files.workspace.jumpLine = file, req.line

	if req.diff != nil && !req.diff.workspace {
		// A tool patch is already in the request; no host read is needed.
		a.files.pending = nil
		a.applyFilesResult(req.seq, fetchChatFileDiff(context.Background(), nil, req))
		return
	}
	// A local target without machine.exec has nothing to read; say so in
	// place of the request instead of keeping the previous answer.
	if req.diff == nil && !isRemoteFilesTarget(target) && a.filesClient() == nil {
		a.files.loading = false
		a.files.pending = nil
		a.files.data = filesData{dir: dir, file: file, err: "hc 未连接"}
		return
	}
	// One single-flight rule serves both targets. The busy flag is the
	// panel's, not a loader's: a remote read and a local read never share a
	// slot, and a reply only ever lands through the seq check.
	if a.files.busy {
		a.files.pending = &req
		if isRemoteFilesTarget(req.target) {
			a.files.remote.started = true
		}
		return
	}
	a.startFilesLoad()
}

// startFilesLoad runs one listing or file read. It never holds a
// ui.Element; the result comes back as plain data through submit. One path
// serves both targets: the source is a remote chat's host or this machine,
// and both answer the same interface.
func (a *App) startFilesLoad() {
	if !a.git.open || a.files.busy {
		return
	}
	req := a.files.req
	if req.target.Root == "" || !a.filesRequestValid(req) {
		a.files.pending = nil
		a.files.loading = false
		return
	}
	// A tool patch needs no read: it is already in the request.
	if req.diff != nil && !req.diff.workspace {
		a.files.pending = nil
		a.files.busy = true
		go func() {
			data := fetchFilesFrom(context.Background(), filesSource{}, req)
			a.submit(func() {
				a.files.busy = false
				a.applyFilesResult(req.seq, data)
				a.startPendingFilesLoad()
			})
		}()
		return
	}
	source, ok := a.filesSourceFor(req.target)
	if !ok {
		a.files.pending = nil
		a.files.loading = false
		a.files.data = filesData{dir: req.dir, file: req.file, err: "hc 未连接"}
		return
	}

	if isRemoteFilesTarget(req.target) {
		a.files.remote.started = true
	}
	a.files.busy = true
	a.files.pending = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
		defer cancel()
		data := fetchFilesFrom(ctx, source, req)
		a.submit(func() {
			a.files.busy = false
			a.applyFilesResult(req.seq, data)
			a.startPendingFilesLoad()
		})
	}()
}

// startPendingFilesLoad runs the request queued behind the one that finished.
func (a *App) startPendingFilesLoad() {
	if next := a.files.pending; next != nil {
		a.files.pending = nil
		a.files.req = *next
		a.startFilesLoad()
	}
}

// fetchFiles reads one directory or one file through this machine's
// machine.exec caller. It is the local shorthand the loader's source builder
// uses; a remote target builds its source from the chat's host.
func fetchFiles(ctx context.Context, client filesRPC, req filesRequest) filesData {
	return fetchFilesFrom(ctx, localFilesSource(client, req.target), req)
}

// fetchFilesFrom reads one directory or one file through the target's host.
// Panel paths stay rooted at the target, so every path sent is
// project-relative and a remote read can never name a local file.
func fetchFilesFrom(ctx context.Context, source filesSource, req filesRequest) filesData {
	if req.diff != nil {
		return fetchChatFileDiff(ctx, source.rpc, req)
	}
	if req.file != "" {
		// An explicit trailing slash means directory. Verify that on the
		// target machine before listing: a read on a regular file succeeds
		// and would look like a one-entry directory. This stays on the
		// panel's own machine.exec caller, which only a local chat link has.
		if req.dirHint && source.rpc != nil {
			reply, err := runFilesOperation(ctx, source.rpc, req.target, filesOperation{Op: "stat", Path: req.file})
			if err != nil {
				return filesData{file: req.file, err: err.Error()}
			}
			if reply.Kind != filesKindDir {
				return filesData{file: req.file, err: "路径不是目录"}
			}
			return filesData{file: req.file, kind: filesKindDir}
		}
		rel, ok := filesHostRel(req.target.Root, req.file)
		if !ok {
			return filesData{file: req.file, err: "路径不在项目内"}
		}
		reply, err := source.files.Read(ctx, source.ref, rel)
		if err != nil {
			if errors.Is(err, host.ErrFileNotRegular) {
				// A directory is browsed instead of shown as a file error.
				return filesData{file: req.file, kind: filesKindDir}
			}
			data := filesData{file: req.file, err: err.Error()}
			// A relative chat link may name a file under a repository root
			// deeper than the project root. Search only after the exact
			// read said the path does not exist, and only once. The search
			// runs here, so a remote target never performs it.
			if err.Error() == "路径不存在" && chatFileFallbackAllowed(req) && source.rpc != nil {
				if fb := fetchChatFileFallback(ctx, source.rpc, req); fb != nil {
					data.err, data.fallback = "", fb
					if len(fb.hits) == 0 {
						data.err, data.fallback = chatFileNoMatch(fb), nil
					}
				}
			}
			return data
		}
		if reply.Image {
			return previewImageResult(req.file, reply)
		}
		return filesData{file: req.file, text: reply.Text, size: int(reply.Size), binary: reply.Binary, truncated: reply.Truncated, revision: reply.Revision}
	}
	rel, ok := filesHostRel(req.target.Root, req.dir)
	if !ok {
		return filesData{dir: req.dir, err: "路径不在项目内"}
	}
	listing, err := source.files.List(ctx, source.ref, rel)
	if err != nil {
		return filesData{dir: req.dir, err: err.Error()}
	}
	entries := make([]pathEntry, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		entries = append(entries, pathEntry{Name: entry.Name, Dir: entry.Dir, Size: entry.Size})
	}
	// The design lists folders first, then files, each by name.
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	return filesData{dir: req.dir, entries: entries}
}

// filesHostRel maps one panel path to the project-relative path a host
// serves. The panel root is the project root, so a path outside it is refused
// rather than sent.
func filesHostRel(root, panelPath string) (string, bool) {
	root, panelPath = filepath.Clean(root), filepath.Clean(panelPath)
	if root == "" || panelPath == "" || panelPath == "." {
		return "", false
	}
	if panelPath == root {
		return "", true
	}
	rel, err := filepath.Rel(root, panelPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// previewImageResult decodes a picture the host read. A picture too large to
// carry or to decode keeps the binary placeholder and says why.
func previewImageResult(path string, reply host.FilesReadResult) filesData {
	if reply.ImageErr != "" {
		return filesData{file: path, binary: true, imageErr: reply.ImageErr}
	}
	if len(reply.Data) == 0 || reply.Size > maxImageBytes || len(reply.Data) > maxImageBytes {
		return filesData{file: path, binary: true, size: int(reply.Size), imageErr: errImageLarge.Error()}
	}
	data := filesData{file: path, size: len(reply.Data)}
	if imageErr := data.setImageBytes(reply.Data); imageErr != "" {
		return filesData{file: path, binary: true, size: len(reply.Data), imageErr: imageErr}
	}
	return data
}

func (a *App) filesDomainMissing() bool {
	return a.hostMissingDomain(host.DomainFiles)
}

// previewFile turns file.read's text into what the panel draws. A NUL
// byte marks binary content, which is never rendered; past the limit only
// the head is kept.
func previewFile(path, text string) filesData {
	data := filesData{file: path, size: len(text)}
	if strings.IndexByte(text, 0) >= 0 {
		data.binary = true
		return data
	}
	if len(text) > filesPreviewLimit {
		data.truncated = true
		text = text[:filesPreviewLimit]
		// Do not cut a UTF-8 rune in half at the boundary.
		for len(text) > 0 {
			r, size := utf8.DecodeLastRuneInString(text)
			if r != utf8.RuneError || size > 1 {
				break
			}
			text = text[:len(text)-1]
		}
	}
	data.text = text
	return data
}

// applyFilesResult installs a result only when it belongs to the newest
// request, so a run switch ignores the old run's reply.
func (a *App) applyFilesResult(seq int, data filesData) {
	if seq != a.files.seq || !a.filesRequestValid(a.files.req) {
		return
	}
	// A chat path was first checked on the target machine: read for an
	// unmarked path, stat for an explicit trailing slash. When it reports a
	// directory, browse it instead. The listing reuses the same binding, so
	// stale replies stay dropped.
	if data.kind == filesKindDir && a.files.req.file != "" && a.files.req.diff == nil {
		req := a.files.req
		a.beginFilesNavigation(filesRequest{target: req.target, dir: req.file, link: req.link, git: req.git})
		return
	}
	// A chat link's missing exact path resolved to candidates or to one
	// real file; this is not an ordinary listing or read.
	if data.fallback != nil {
		a.applyChatFileFallback(data.fallback)
		return
	}
	// The listing changed even though its request's seq did not, so the
	// rows cached from the previous one must not outlive it.
	a.files.rows = nil
	a.files.data = data
	a.files.loading = false
	if isRemoteFilesTarget(a.files.req.target) {
		a.files.remote.loaded = true
	}
	if data.notice != "" {
		a.files.notice = data.notice
		if data.diff != nil {
			// The diff ran on the resolved path; opening the file from it
			// must name that path and must not search again.
			a.files.req.file = data.file
			a.files.req.linkRef, a.files.req.fallbackDone = "", true
		}
	}
	if data.file == "" && data.err == "" {
		a.files.navigation = data
	}
	if data.file != "" && data.err == "" && data.diff == nil {
		a.files.workspace.document = filesDocument{target: a.files.req.target, path: data.file, original: data.text, text: data.text, revision: data.revision}
	}
}

// resetFiles drops the projection and invalidates an in-flight read.
func (a *App) resetFiles() {
	if a.files.workspace.dirty() || a.files.workspace.saving {
		a.files.workspace.next = &filesRequest{}
		return
	}
	a.files.gitFile = nil
	a.files.remote = remoteFilesPanel{}
	a.files.notice = ""
	a.files.workspace.searchSeq++
	a.files.workspace.searching, a.files.workspace.searched = false, false
	a.files.workspace.hits, a.files.workspace.limited, a.files.workspace.skipped = nil, false, 0
	a.files.workspace.selected, a.files.workspace.resultRow = -1, -1
	a.files.workspace.document = filesDocument{}
	a.files.navigation = filesData{}
	a.files.workspace.markdownSource = false
	a.files.workspace.markdownAnchor, a.files.workspace.markdownAnchorVersion = "", 0
	a.files.seq++
	a.files.loading = false
	a.files.pending = nil
	a.files.req = filesRequest{}
	a.files.data = filesData{}
}

// filesCurrentPath is the directory being listed or the file being read.
func (a *App) filesCurrentPath() string {
	if a.files.req.file != "" {
		return a.files.req.file
	}
	if a.files.req.dir != "" {
		return a.files.req.dir
	}
	return a.files.req.target.Root
}

// filesCurrentDir is the directory a child name is resolved against.
func (a *App) filesCurrentDir() string {
	if a.files.req.file != "" {
		return filepath.Dir(a.files.req.file)
	}
	if a.files.req.dir != "" {
		return a.files.req.dir
	}
	return a.files.req.target.Root
}

// enterFilesDir lists one child directory. ".." is the parent.
func (a *App) enterFilesDir(name string) {
	if name == "" {
		return
	}
	if name == ".." {
		a.filesUp()
		return
	}
	dir := a.filesCurrentDir()
	if dir == "" {
		return
	}
	a.beginFilesRequest(a.files.req.target, filepath.Join(dir, name), "")
}

// openFilesFile reads one child file.
func (a *App) openFilesFile(name string) {
	if name == "" {
		return
	}
	dir := a.filesCurrentDir()
	if dir == "" {
		return
	}
	a.beginFilesRequest(a.files.req.target, "", filepath.Join(dir, name))
}

// filesUp moves to the parent, never above the run's cwd. From a file it
// returns to the file's directory.
func (a *App) filesUp() {
	up, ok := filesUpPath(a.files.req.target.Root, a.filesCurrentPath())
	if !ok {
		return
	}
	a.beginFilesRequest(a.files.req.target, up, "")
}

func (a *App) filesCanGoUp() bool {
	_, ok := filesUpPath(a.files.req.target.Root, a.filesCurrentPath())
	return ok
}

// retryFiles repeats the last request; with no target it reloads the
// selection.
func (a *App) retryFiles() {
	if a.files.req.target.Root == "" {
		a.loadFiles()
		return
	}
	req := a.files.req
	a.beginFilesNavigation(req)
}

// filesInside reports whether path is root or a descendant of it.
func filesInside(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// filesUpPath is the parent of path when it stays inside root. The root
// itself has no parent.
func filesUpPath(root, path string) (string, bool) {
	if root == "" || path == "" {
		return root, false
	}
	root = filepath.Clean(root)
	path = filepath.Clean(path)
	if path == root || !filesInside(root, path) {
		return root, false
	}
	parent := filepath.Dir(path)
	if !filesInside(root, parent) {
		return root, false
	}
	return parent, true
}

// filesRelativePath is what the header shows; the absolute path stays in
// the tooltip.
func filesRelativePath(root, path string) string {
	if root == "" || path == "" {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return path
	}
	return rel
}

// formatBytes is the size shown for binary files.
func formatBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, unit := range []string{"KB", "MB", "GB"} {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%.1f TB", value/1024)
}

// filesListRow is one row of the Files list. path is what the row stands
// for: the child's absolute path, or the parent's for "..". The List keys
// its rows by it, so the place and the choice follow the path rather than
// the row's number as listings change.
type filesListRow struct {
	name    string
	dir     bool
	up      bool
	caption bool
	size    int64
	path    string
}

// filesRows is the listing as rows: the parent when there is one, then
// every entry. The rows are plain data, built once per listing; the List
// builds only the rows it shows.
func (a *App) filesRows() []filesListRow {
	f := &a.files
	if f.rows != nil && f.rowsSeq == f.seq {
		return f.rows
	}
	entries := f.data.entries
	rows := make([]filesListRow, 0, len(entries)+1)
	// The listing's own directory names its rows. During a reload data is
	// the previous listing while req already names the next one, so the
	// rows stay joined to the directory they came from.
	dir := f.data.dir
	if dir == "" {
		dir = a.filesCurrentDir()
	}
	if up, ok := filesUpPath(f.req.target.Root, dir); ok {
		rows = append(rows, filesListRow{name: "..", dir: true, up: true, path: up})
	}
	var files []filesListRow
	for _, entry := range entries {
		row := filesListRow{name: entry.Name, dir: entry.Dir, size: entry.Size, path: filepath.Join(dir, entry.Name)}
		if entry.Dir {
			rows = append(rows, row)
		} else {
			files = append(files, row)
		}
	}
	// The design separates the folders from the files they contain with one
	// quiet caption; a directory of files only needs no second head.
	if len(files) > 0 && len(rows) > 0 {
		rows = append(rows, filesListRow{name: "文件", caption: true, path: dir + "\x00caption"})
	}
	rows = append(rows, files...)
	f.rows, f.rowsSeq = rows, f.seq
	return rows
}

// activateFilesRow is what a double click or Enter on a row does: ".."
// goes up, a directory is entered, a file is opened.
func (a *App) activateFilesRow(row filesListRow) {
	switch {
	case row.caption:
		return
	case row.up:
		a.filesUp()
	case row.dir:
		a.enterFilesDir(row.name)
	default:
		a.openFilesFile(row.name)
	}
}
