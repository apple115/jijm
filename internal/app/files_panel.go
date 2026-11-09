package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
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

// filesRPC is the part of *hc.Client the Files panel uses. It is an
// interface only so tests can answer without a connection.
type filesRPC interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
	FileRead(ctx context.Context, on, path string) (string, error)
}

// filesTarget names the machine and root directory the panel browses.
// key identifies the run or project so a selection change reloads.
type filesTarget struct {
	key  string
	on   string
	root string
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
	link    *chatFileBinding
	diff    *chatFileDiffRequest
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

	// image is the decoded picture of an image file. imageErr explains
	// why it could not be decoded, so the placeholder can say that much.
	image    ui.ImageSource
	imageErr string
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

	// list is the Files list's place and choice. selected is the row it
	// chose, -1 for none. It is a field rather than a local so the List
	// can keep the choice across the layout passes of a frame.
	list     ui.ListState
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

	workspace  filesWorkspace
	navigation filesData

	// rpc is a test seam. Production leaves it nil and uses a.hc.
	rpc filesRPC
}

// filesTarget binds the panel to the selected run first, because a run's
// cwd is where its worker lives; a project is the fallback.
func (a *App) filesTarget() (filesTarget, bool) {
	if next := a.files.workspace.next; next != nil && next.link != nil && a.chatFileBindingValid(next.link) {
		return next.target, true
	}
	if link := a.files.req.link; link != nil && a.chatFileBindingValid(link) {
		return link.target, true
	}
	if r, ok := a.selected(); ok {
		if root := strings.TrimSpace(r.Cwd); root != "" {
			return filesTarget{key: "run:" + r.ID, on: r.Host, root: filepath.Clean(root)}, true
		}
	}
	if p, ok := a.selectedProject(); ok {
		if root := strings.TrimSpace(p.Path); root != "" {
			return filesTarget{
				key:  "project:" + p.ID,
				on:   p.Machine,
				root: filepath.Clean(root),
			}, true
		}
	}
	return filesTarget{}, false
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
	if next := a.files.workspace.next; next != nil && next.link != nil {
		if a.chatFileBindingValid(next.link) {
			return
		}
		a.files.workspace.next = nil
	}
	target, ok := a.filesTarget()
	if !ok {
		if a.files.req.target.key != "" {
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
	target, ok := a.filesTarget()
	if !ok {
		a.resetFiles()
		return
	}
	a.beginFilesRequest(target, target.root, "")
}

// beginFilesRequest invalidates older results and either starts the read
// or queues it behind the one in flight.
func (a *App) beginFilesRequest(target filesTarget, dir, file string) {
	req := filesRequest{target: target, dir: dir, file: file}
	if target == a.files.req.target && a.chatFileBindingValid(a.files.req.link) {
		req.link = a.files.req.link
	}
	a.beginFilesNavigation(req)
}

func (a *App) beginFilesNavigation(req filesRequest) {
	if !a.chatFileBindingValid(req.link) {
		return
	}
	target, dir, file := req.target, req.dir, req.file
	if a.files.workspace.dirty() || a.files.workspace.saving {
		a.files.workspace.next = &req
		return
	}
	if a.files.req.target != target {
		a.files.navigation = filesData{}
		a.files.workspace.searchSeq++
		a.files.workspace.searching = false
		a.files.workspace.hits = nil
		a.files.workspace.searched = false
		a.files.workspace.query = ""
	}
	a.files.workspace.document = filesDocument{}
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
		a.files.pending = nil
		a.applyFilesResult(req.seq, fetchChatFileDiff(context.Background(), nil, req))
		return
	}
	client := a.filesClient()
	if client == nil {
		a.files.loading = false
		a.files.pending = nil
		a.files.data = filesData{dir: dir, file: file, err: "hc 未连接"}
		return
	}
	if a.files.busy {
		req := a.files.req
		a.files.pending = &req
		return
	}
	a.startFilesLoad()
}

// startFilesLoad runs one listing or file read. It never holds a
// ui.Element; the result comes back as plain data through submit.
func (a *App) startFilesLoad() {
	if !a.git.open || a.files.busy {
		return
	}
	req := a.files.req
	client := a.filesClient()
	if client == nil || req.target.root == "" || !a.chatFileBindingValid(req.link) {
		a.files.pending = nil
		a.files.loading = false
		return
	}

	a.files.busy = true
	a.files.pending = nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
		defer cancel()
		data := fetchFiles(ctx, client, req)
		a.submit(func() {
			a.files.busy = false
			a.applyFilesResult(req.seq, data)
			if next := a.files.pending; next != nil {
				a.files.pending = nil
				a.files.req = *next
				a.startFilesLoad()
			}
		})
	}()
}

// fetchFiles reads one directory or one file on the target machine.
func fetchFiles(ctx context.Context, client filesRPC, req filesRequest) filesData {
	if req.diff != nil {
		return fetchChatFileDiff(ctx, client, req)
	}
	if req.file != "" {
		// An explicit trailing slash means directory. Verify that on the
		// target machine before listing: "ls" on a regular file succeeds and
		// prints the file, which would look like a one-entry directory.
		if req.dirHint {
			reply, err := runFilesOperation(ctx, client, req.target, filesOperation{Op: "stat", Path: req.file})
			if err != nil {
				return filesData{file: req.file, err: err.Error()}
			}
			if reply.Kind != filesKindDir {
				return filesData{file: req.file, err: "路径不是目录"}
			}
			return filesData{file: req.file, kind: filesKindDir}
		}
		if _, ok := imageMime(req.file); ok {
			return previewImageFile(ctx, client, req)
		}
		reply, err := runFilesOperation(ctx, client, req.target, filesOperation{Op: "read", Path: req.file})
		if err != nil {
			return filesData{file: req.file, err: err.Error(), kind: reply.Kind}
		}
		return filesData{file: req.file, text: reply.Text, size: reply.Size, binary: reply.Binary, truncated: reply.Truncated, revision: reply.Revision}
	}
	entries, err := listPathDir(ctx, client, req.target.on, req.dir)
	if err != nil {
		return filesData{dir: req.dir, err: err.Error()}
	}
	return filesData{dir: req.dir, entries: entries}
}

// previewImageFile decodes a picture for the panel. A local file is read
// from disk; a remote file comes back as base64 from machine.exec, because
// file.read carries text over JSON and would corrupt binary bytes before
// this side ever sees them. A picture that is too large or does not decode
// keeps the binary placeholder and says why.
func previewImageFile(ctx context.Context, client filesRPC, req filesRequest) filesData {
	var data []byte
	if req.target.on == "" {
		info, err := os.Stat(req.file)
		if err != nil {
			return filesData{file: req.file, err: err.Error()}
		}
		if info.IsDir() {
			return filesData{file: req.file, err: "是一个目录", kind: filesKindDir}
		}
		if info.Size() > maxImageBytes {
			return filesData{file: req.file, binary: true, size: int(info.Size()), imageErr: errImageLarge.Error()}
		}
		data, err = os.ReadFile(req.file)
		if err != nil {
			return filesData{file: req.file, err: err.Error()}
		}
	} else {
		var failure string
		data, failure = readRemoteImage(ctx, client, req.target.on, req.file)
		if failure != "" {
			return filesData{file: req.file, binary: true, imageErr: failure}
		}
	}
	if len(data) > maxImageBytes {
		return filesData{file: req.file, binary: true, size: len(data), imageErr: errImageLarge.Error()}
	}
	src, err := decodePicture(data)
	if err != nil {
		imageErr := "无法解码图片"
		if errors.Is(err, errImagePixels) {
			imageErr = errImagePixels.Error()
		}
		return filesData{file: req.file, binary: true, size: len(data), imageErr: imageErr}
	}
	return filesData{file: req.file, size: len(data), image: src}
}

// readRemoteImage runs base64 on the target machine and decodes its answer.
// Argv keeps the path out of a shell, so spaces and metacharacters stay
// literal. A non-empty reason means no bytes could be recovered.
func readRemoteImage(ctx context.Context, client filesRPC, on, path string) ([]byte, string) {
	result, err := client.Exec(ctx, hc.ExecSpec{On: on, Argv: []string{"base64", path}})
	if err != nil {
		return nil, "远程图片读取失败：" + err.Error()
	}
	switch {
	case result.TimedOut:
		return nil, "远程图片读取超时"
	case result.Truncated:
		return nil, errImageLarge.Error()
	case result.Code == nil:
		return nil, "远程图片读取失败：base64 未返回退出码"
	case *result.Code != 0:
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return nil, fmt.Sprintf("远程图片读取失败：base64 退出 %d：%s", *result.Code, msg)
		}
		return nil, fmt.Sprintf("远程图片读取失败：base64 退出 %d", *result.Code)
	}

	encoded := strings.Join(strings.Fields(result.Stdout), "")
	if base64.StdEncoding.DecodedLen(len(encoded)) > maxImageBytes {
		return nil, errImageLarge.Error()
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "远程图片读取失败：base64 输出无法解码"
	}
	if len(data) == 0 {
		return nil, "远程图片读取失败：base64 输出为空"
	}
	return data, ""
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
	if seq != a.files.seq || !a.chatFileBindingValid(a.files.req.link) {
		return
	}
	// A chat path was first checked on the target machine: read for an
	// unmarked path, stat for an explicit trailing slash. When it reports a
	// directory, browse it instead. The listing reuses the same binding, so
	// stale replies stay dropped.
	if data.kind == filesKindDir && a.files.req.file != "" && a.files.req.diff == nil {
		req := a.files.req
		a.beginFilesNavigation(filesRequest{target: req.target, dir: req.file, link: req.link})
		return
	}
	// The listing changed even though its request's seq did not, so the
	// rows cached from the previous one must not outlive it.
	a.files.rows = nil
	a.files.data = data
	a.files.loading = false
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
	a.files.workspace.searchSeq++
	a.files.workspace.searching = false
	a.files.workspace.document = filesDocument{}
	a.files.navigation = filesData{}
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
	return a.files.req.target.root
}

// filesCurrentDir is the directory a child name is resolved against.
func (a *App) filesCurrentDir() string {
	if a.files.req.file != "" {
		return filepath.Dir(a.files.req.file)
	}
	if a.files.req.dir != "" {
		return a.files.req.dir
	}
	return a.files.req.target.root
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
	up, ok := filesUpPath(a.files.req.target.root, a.filesCurrentPath())
	if !ok {
		return
	}
	a.beginFilesRequest(a.files.req.target, up, "")
}

func (a *App) filesCanGoUp() bool {
	_, ok := filesUpPath(a.files.req.target.root, a.filesCurrentPath())
	return ok
}

// retryFiles repeats the last request; with no target it reloads the
// selection.
func (a *App) retryFiles() {
	if a.files.req.target.root == "" {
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

// filesPanelView is the Files tab. Every action is a glyph with a
// tooltip; paths and names are data. A wide panel splits into the
// directory and the document, as the calm artboard does.
func (a *App) filesPanelView(c *ui.Context) {
	a.files.workspace.searchWide = false
	panel := ui.Column(c).Grow(1).FillWidth().MinHeight(0).Label("files panel").Children(func() {
		a.filesHeader(c)
		if a.files.data.diff != nil && a.files.data.err == "" && !a.files.loading {
			a.filesDocumentBar(c)
			a.filesNotices(c)
			a.chatFileDiffView(c)
			return
		}
		if a.inspectorWide(c) && a.files.req.target.root != "" {
			a.files.workspace.searchWide = true
			a.filesSearchRow(c)
			a.filesWorkspaceView(c)
			return
		}
		a.filesDocumentBar(c)
		a.filesNotices(c)
		if a.files.req.target.root == "" {
			a.filesEmptyState(c)
			return
		}
		switch {
		case a.files.loading:
			a.filesLoadingView(c)
		case a.files.data.err != "":
			a.filesErrorState(c)
		case a.files.req.file != "":
			a.filesPreviewView(c)
		default:
			a.filesListView(c)
		}
	})
	// Cmd-F reaches the Files search while the keyboard is in this panel.
	// The editor takes it first and sets the same flag.
	if a.files.workspace.searchWide && panel.Shortcut(ui.Cmd, ui.KeyF) {
		a.files.workspace.focusSearch = true
	}
}

func (a *App) filesHeader(c *ui.Context) {
	t := c.Theme()
	target := a.files.req.target
	path := a.filesCurrentPath()
	rel := filesRelativePath(target.root, path)

	ui.Row(c).Label("files panel header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconFolder).FontSize(13).TextColor(t.TextMuted).Shrink(0)
		if path != "" {
			filesBreadcrumb(c, target.root, rel, path)
		} else {
			ui.Spacer(c)
		}
		if a.files.loading {
			a.spinner(c, "files", t.TextMuted)
		}
		if a.files.data.truncated {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
				Tooltip(filesTruncationTip())
		}
		upReason := ""
		refreshReason := ""
		switch {
		case target.root == "":
			upReason, refreshReason = "选择一个运行或项目", "选择一个运行或项目"
		case a.files.loading:
			upReason, refreshReason = "正在加载", "正在加载"
		case !a.filesCanGoUp():
			upReason = "已在根目录"
		}
		filesIconButtonReason(c, iconUp, "files up", "上级目录", upReason,
			target.root == "" || !a.filesCanGoUp() || a.files.loading, a.filesUp)
		filesIconButtonReason(c, iconRefresh, "refresh files", "刷新", refreshReason,
			target.root == "" || a.files.loading, a.retryFiles)
	})
}

// filesTruncationTip derives the preview limit from the constant that
// actually truncates the read.
func filesTruncationTip() string {
	return fmt.Sprintf("只读预览：超过 %d KiB", filesPreviewLimit/1024)
}

func (a *App) filesEmptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, iconFolder).FontSize(26).TextColor(t.TextMuted).
			Label("no files target").Tooltip("选择一个运行或项目")
		ui.Text(c, "文件").FontSize(13).TextColor(t.Text).Tooltip("选择一个运行或项目")
		ui.Text(c, "选择一个运行或项目").FontSize(12).TextColor(t.TextMuted)
	})
}

func (a *App) filesErrorState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, a.files.data.err).FontSize(12).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.files.data.err)
		iconButton(c, iconRefresh, "retry files", "重试", false, a.retryFiles)
	})
}

// filesListRow is one row of the Files list. path is what the row stands
// for: the child's absolute path, or the parent's for "..". The List keys
// its rows by it, so the place and the choice follow the path rather than
// the row's number as listings change.
type filesListRow struct {
	name string
	dir  bool
	up   bool
	path string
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
	if up, ok := filesUpPath(f.req.target.root, dir); ok {
		rows = append(rows, filesListRow{name: "..", dir: true, up: true, path: up})
	}
	for _, entry := range entries {
		rows = append(rows, filesListRow{
			name: entry.Name,
			dir:  entry.Dir,
			path: filepath.Join(dir, entry.Name),
		})
	}
	f.rows, f.rowsSeq = rows, f.seq
	return rows
}

// activateFilesRow is what a double click or Enter on a row does: ".."
// goes up, a directory is entered, a file is opened.
func (a *App) activateFilesRow(row filesListRow) {
	switch {
	case row.up:
		a.filesUp()
	case row.dir:
		a.enterFilesDir(row.name)
	default:
		a.openFilesFile(row.name)
	}
}

func (a *App) filesListView(c *ui.Context) {
	a.filesListBody(c, false)
}

// filesListBody draws the navigation head and the listing. While loading
// the rows stay visible but submits are ignored, so a slow read cannot be
// raced by a click on the old directory.
func (a *App) filesListBody(c *ui.Context, loading bool) {
	t := c.Theme()
	rows := a.filesRows()
	if len(rows) == 0 {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, iconFolder).FontSize(24).TextColor(t.TextMuted).Tooltip("空目录")
			ui.Text(c, "空目录").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	filesNavHead(c, a.files.req.target.root, a.files.data.dir, len(a.files.data.entries))
	a.files.list.Key = func(i int) any { return rows[i].path }
	if a.files.list.Selected == nil {
		a.files.selected = -1
		a.files.list.Selected = &a.files.selected
	}
	if a.files.scrollTop {
		a.files.list.ScrollTo(0, ui.Start)
		a.files.scrollTop = false
	}
	a.files.builtRows = 0
	selected := a.files.selected
	var list ui.Element
	ui.Themed(c, filesListAppearance(t)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		list = ui.List(c, &a.files.list, len(rows), func(i int) {
			a.files.builtRows++
			filesRow(c, rows[i], i == selected, t)
		}).Grow(1).FillWidth().Gap(1)
	})
	if !loading && list.Submitted() {
		if i := a.files.selected; i >= 0 && i < len(rows) {
			a.activateFilesRow(rows[i])
		}
	}
}

// filesLoadingView keeps the previous listing visible under a loading row.
// A first read, or a file preview, has no listing to keep and shows only
// the loading sentence.
func (a *App) filesLoadingView(c *ui.Context) {
	t := c.Theme()
	if data := a.files.data; data.file == "" && data.dir != "" && data.err == "" {
		label, path := "正在读取目录…", a.files.req.dir
		if a.files.req.file != "" {
			label, path = "正在读取文件…", a.files.req.file
		}
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Row(c).Height(28).Padding(0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
				a.spinner(c, "files loading", t.TextMuted)
				ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).
					SingleLine().Tooltip(a.files.req.target.on + ":" + path)
			})
			a.filesListBody(c, true)
		})
		return
	}
	ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
		a.spinner(c, "files loading", t.TextMuted)
		ui.Text(c, "正在读取…").FontSize(12).TextColor(t.TextMuted)
	})
}

func (a *App) filesPreviewView(c *ui.Context) {
	t := c.Theme()
	data := a.files.data
	if data.image != nil {
		ui.Column(c).Grow(1).FillWidth().Padding(12).Children(func() {
			ui.Image(c, data.image).FillWidth().Grow(1).Fit(ui.Contain).
				Radius(4).Label("image preview")
		})
		return
	}
	if data.binary {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, iconFile).FontSize(26).TextColor(t.TextMuted).
				Tooltip("二进制文件（含 NUL 字节）")
			ui.Text(c, formatBytes(data.size)).Font("monospace").FontSize(12).
				TextColor(t.TextMuted)
			if data.imageErr != "" {
				ui.Text(c, data.imageErr).FontSize(12).TextColor(t.Danger).
					Tooltip(data.imageErr)
			}
		})
		return
	}
	text := data.text
	if a.files.workspace.document.path == data.file {
		text = a.files.workspace.document.text
	}
	if text == "" {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, iconFile).FontSize(24).TextColor(t.TextMuted).Tooltip("空文件")
			ui.Text(c, "空文件").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	a.filesEditorView(c, data.file, text, true, "files preview")
	filesStatusBar(c, data.file, text)
}
