package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"jijm/internal/host"
)

const (
	filesPreviewLimit = 512 * 1024
	filesTimeout      = 20 * time.Second

	filesKindDir = "dir"
)

type gitFileBinding struct {
	on   string
	root string
}

func (b gitFileBinding) filesTarget() filesTarget {
	return filesTarget{Key: "git:" + b.on + "\x00" + b.root, On: b.on, Root: b.root}
}

func (a *App) gitFileBindingValid(b *gitFileBinding) bool {
	if b == nil {
		return true
	}
	target, ok := a.gitTarget()
	return ok && b.on == target.on && samePath(b.root, target.cwd)
}

type filesRequest struct {
	seq    int
	target filesTarget
	dir    string
	file   string

	dirHint bool
	line    int
	anchor  string
	link    *chatFileBinding

	git  *gitFileBinding
	diff *chatFileDiffRequest

	linkRef      string
	fallbackDone bool

	notice string
}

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

	filesDataViewState
	imageErr string

	fallback *filesFallback

	notice string
}

type filesPanelState struct {
	loading bool
	busy    bool
	pending *filesRequest
	seq     int
	req     filesRequest
	data    filesData

	filesPanelViewState
	selected int

	scrollTop bool

	builtRows int

	rows    []filesListRow
	rowsSeq int

	gitFile *gitFileBinding

	workspace  filesWorkspace
	navigation filesData

	// Chat file diff sections built for one diff content. Their
	// DiffStates are kept across frames like the git panel's sections;
	// rebuilding them per render would redo the diff computation and
	// lose expanded separators every frame.
	cachedChatDiff     []gitDiffSection
	cachedChatDiffSig  string
	cachedChatDiffDone bool

	notice string

	rpc filesRPC

	remote remoteFilesPanel
}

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

	if c := a.active(); c != nil && !a.chatIsRemote(c) && ChatRoleOf(c.meta) != ChatRoleBot {
		if strings.TrimSpace(c.meta.RepoPath) != "" || strings.TrimSpace(c.meta.WorktreePath) != "" {
			if p, ok := a.projectByID(c.meta.ProjectID); ok {
				if root := chatWorkspaceCwdFor(p, c.meta); root != "" {
					return filesTarget{Key: "chatws:" + c.meta.ID + "\x00" + root, On: p.Machine, Root: filepath.Clean(root)}, true
				}
			}
		}
	}
	if r, ok := a.selected(); ok {
		if root := strings.TrimSpace(r.Cwd); root != "" {
			return filesTarget{Key: "run:" + r.ID, On: r.Host, Root: filepath.Clean(root)}, true
		}
	}
	if c := a.active(); c != nil && strings.TrimSpace(c.meta.ProjectID) == "" && ChatRoleOf(c.meta) != ChatRoleBot {
		if r, ok := a.agentHarnessRun(c); ok {
			if root := strings.TrimSpace(r.Cwd); root != "" {
				return filesTarget{Key: "run:" + r.ID, On: r.Host, Root: filepath.Clean(root)}, true
			}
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

func (a *App) syncFilesPanel() {
	a.ensureFilesLoaded()
}

func (a *App) ensureFilesLoaded() {
	if !a.git.open {
		return
	}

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

func (a *App) loadFiles() {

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

func (a *App) beginFilesRequest(target filesTarget, dir, file string) {
	a.beginFilesRequestAt(target, dir, file, 0)
}

func (a *App) beginFilesRequestAt(target filesTarget, dir, file string, line int) {
	req := filesRequest{target: target, dir: dir, file: file, line: line}
	if target == a.files.req.target && a.chatFileBindingValid(a.files.req.link) {
		req.link = a.files.req.link
	}
	req.git = a.filesGitBinding(target)
	a.beginFilesNavigation(req)
}

func (a *App) filesGitBinding(target filesTarget) *gitFileBinding {
	if g := a.files.gitFile; g != nil && a.gitFileBindingValid(g) && target == g.filesTarget() {
		return g
	}
	return nil
}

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

	a.files.workspace.markdownSource = req.line > 0
	if req.line == 0 && req.anchor != "" {
		a.files.workspace.markdownAnchor = req.anchor
		a.files.workspace.markdownAnchorVersion++
	} else {
		a.files.workspace.markdownAnchor, a.files.workspace.markdownAnchorVersion = "", 0
	}
	a.files.workspace.saveErr = ""
	a.files.workspace.next = nil

	if a.files.req.target != target || a.files.req.dir != dir || a.files.req.file != "" {
		a.files.selected = -1
		a.files.scrollTop = true
	}
	a.files.seq++
	a.files.loading = true

	if a.files.req.target != target {
		a.files.data = filesData{}
	}
	req.seq = a.files.seq
	a.files.req = req
	a.files.workspace.jumpPath, a.files.workspace.jumpLine = file, req.line

	if req.diff != nil && !req.diff.workspace {

		a.files.pending = nil
		a.applyFilesResult(req.seq, fetchChatFileDiff(context.Background(), nil, req))
		return
	}

	if req.diff == nil && !isRemoteFilesTarget(target) && a.filesClient() == nil {
		a.files.loading = false
		a.files.pending = nil
		a.files.data = filesData{dir: dir, file: file, err: "hc 未连接"}
		return
	}

	if a.files.busy {
		a.files.pending = &req
		if isRemoteFilesTarget(req.target) {
			a.files.remote.started = true
		}
		return
	}
	a.startFilesLoad()
}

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

func (a *App) startPendingFilesLoad() {
	if next := a.files.pending; next != nil {
		a.files.pending = nil
		a.files.req = *next
		a.startFilesLoad()
	}
}

func fetchFilesFrom(ctx context.Context, source filesSource, req filesRequest) filesData {
	if req.diff != nil {
		return fetchChatFileDiff(ctx, source.rpc, req)
	}
	if req.file != "" {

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

				return filesData{file: req.file, kind: filesKindDir}
			}
			data := filesData{file: req.file, err: err.Error()}

			if isFilesPathMissingErr(err) && chatFileFallbackAllowed(req) && source.rpc != nil {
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

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	return filesData{dir: req.dir, entries: entries}
}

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

func (a *App) applyFilesResult(seq int, data filesData) {
	if seq != a.files.seq || !a.filesRequestValid(a.files.req) {
		return
	}

	if data.kind == filesKindDir && a.files.req.file != "" && a.files.req.diff == nil {
		req := a.files.req
		a.beginFilesNavigation(filesRequest{target: req.target, dir: req.file, link: req.link, git: req.git})
		return
	}

	if data.fallback != nil {
		a.applyChatFileFallback(data.fallback)
		return
	}

	a.files.rows = nil
	a.files.data = data
	a.files.loading = false
	if isRemoteFilesTarget(a.files.req.target) {
		a.files.remote.loaded = true
	}
	if data.notice != "" {
		a.files.notice = data.notice
		if data.diff != nil {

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

func (a *App) filesCurrentPath() string {
	if a.files.req.file != "" {
		return a.files.req.file
	}
	if a.files.req.dir != "" {
		return a.files.req.dir
	}
	return a.files.req.target.Root
}

func (a *App) filesCurrentDir() string {
	if a.files.req.file != "" {
		return filepath.Dir(a.files.req.file)
	}
	if a.files.req.dir != "" {
		return a.files.req.dir
	}
	return a.files.req.target.Root
}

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

func (a *App) filesUp() {
	up, ok := filesUpPath(a.files.req.target.Root, a.filesCurrentPath())
	if !ok {
		return
	}
	a.beginFilesRequest(a.files.req.target, up, "")
}

func (a *App) retryFiles() {
	if a.files.req.target.Root == "" {
		a.loadFiles()
		return
	}
	req := a.files.req
	a.beginFilesNavigation(req)
}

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

type filesListRow struct {
	name    string
	dir     bool
	up      bool
	caption bool
	size    int64
	path    string
}

func (a *App) filesRows() []filesListRow {
	f := &a.files
	if f.rows != nil && f.rowsSeq == f.seq {
		return f.rows
	}
	entries := f.data.entries
	rows := make([]filesListRow, 0, len(entries)+1)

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

	if len(files) > 0 && len(rows) > 0 {
		rows = append(rows, filesListRow{name: "文件", caption: true, path: dir + "\x00caption"})
	}
	rows = append(rows, files...)
	f.rows, f.rowsSeq = rows, f.seq
	return rows
}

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
