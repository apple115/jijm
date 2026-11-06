package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

type filesDocument struct {
	target                         filesTarget
	path, original, text, revision string
}

type filesWorkspace struct {
	document                              filesDocument
	saving                                bool
	saveErr                               string
	next                                  *filesRequest
	query                                 string
	content, searching, searched, limited bool
	searchSeq, skipped                    int
	searchErr                             string
	hits                                  []filesHit
	selected                              int
	results                               ui.ListState
	nav                                   ui.ListState
	navSelected                           int
	jumpPath                              string
	jumpLine                              int
}

func (w *filesWorkspace) dirty() bool { return w.document.text != w.document.original }

func (a *App) saveFilesDocument() {
	w := &a.files.workspace
	doc := w.document
	if w.saving || !w.dirty() || doc.revision == "" {
		return
	}
	if len(doc.text) > filesEditLimit || !utf8.ValidString(doc.text) || strings.ContainsRune(doc.text, 0) {
		w.saveErr = "仅支持不含 NUL、128 KiB 以内的 UTF-8 文本"
		return
	}
	w.saving, w.saveErr = true, ""
	client := a.filesClient()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
		defer cancel()
		reply, err := runFilesOperation(ctx, client, doc.target, filesOperation{Op: "save", Path: doc.path, Text: doc.text, Revision: doc.revision})
		a.submit(func() { a.applyFilesSave(doc, reply, err) })
	}()
}

func (a *App) applyFilesSave(doc filesDocument, reply filesReply, err error) {
	w := &a.files.workspace
	// Completion belongs to the captured document, never the current run.
	if w.document.target != doc.target || w.document.path != doc.path || w.document.revision != doc.revision {
		return
	}
	w.saving = false
	if err != nil {
		w.saveErr = err.Error()
		return
	}
	w.document.original, w.document.revision = doc.text, reply.Revision
	a.files.data.text, a.files.data.revision = doc.text, reply.Revision
	w.saveErr = ""
	if !w.dirty() {
		a.continueFilesNavigation()
	}
}

func (a *App) continueFilesNavigation() {
	w := &a.files.workspace
	if w.next == nil {
		return
	}
	next := *w.next
	w.next = nil
	if next.target.root == "" {
		a.resetFiles()
		return
	}
	a.beginFilesNavigation(next)
}

func (a *App) discardFilesDocument() {
	w := &a.files.workspace
	if w.saving {
		return
	}
	w.document.text = w.document.original
	w.saveErr = ""
	if w.next != nil {
		a.continueFilesNavigation()
	} else {
		a.retryFiles()
	}
}

func (a *App) searchFiles() {
	w := &a.files.workspace
	if strings.TrimSpace(w.query) == "" {
		return
	}
	w.searchSeq++
	seq, target, client := w.searchSeq, a.files.req.target, a.filesClient()
	op := filesOperation{Op: "search", Query: w.query, Content: w.content}
	w.searching, w.searched, w.searchErr, w.hits = true, true, "", nil
	w.selected = -1
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
		defer cancel()
		reply, err := runFilesOperation(ctx, client, target, op)
		a.submit(func() { a.applyFilesSearch(seq, target, reply, err) })
	}()
}

func (a *App) applyFilesSearch(seq int, target filesTarget, reply filesReply, err error) {
	w := &a.files.workspace
	if seq != w.searchSeq || target != a.files.req.target {
		return
	}
	w.searching = false
	if err != nil {
		w.searchErr = err.Error()
		return
	}
	w.hits, w.limited, w.skipped = reply.Hits, reply.Limited, reply.Skipped
	w.results.ScrollTo(0, ui.Start)
}

func (a *App) openFilesHit(index int) {
	w := &a.files.workspace
	if index < 0 || index >= len(w.hits) {
		return
	}
	hit := w.hits[index]
	w.selected, w.jumpPath, w.jumpLine = index, hit.Path, hit.Line
	if hit.Path == w.document.path {
		return
	}
	a.beginFilesNavigation(filesRequest{target: a.files.req.target, file: hit.Path, line: hit.Line, link: a.files.req.link})
}

var iconFilesSave = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h12l4 4v12a2 2 0 0 1-2 2Z"/><path d="M7 3v6h10V3M7 21v-8h10v8"/></svg>`)

func (a *App) filesDocumentBar(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	if w.document.path == "" {
		return
	}
	ui.Row(c).FillWidth().Padding(4, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		on := w.document.target.on
		if on == "" {
			on = "local"
		}
		ui.Text(c, on).FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1).Tooltip(w.document.path)
		switch {
		case w.saving:
			a.spinner(c, "files saving", t.Accent)
		case w.dirty():
			ui.Icon(c, iconAlert).FontSize(13).TextColor(t.Warning).Label("files unsaved").Tooltip("未保存")
		case w.document.revision == "":
			ui.Icon(c, iconLock).FontSize(13).TextColor(t.TextMuted).Label("files read only").Tooltip("只读")
		default:
			ui.Icon(c, iconCheck).FontSize(13).TextColor(t.Success).Label("files saved").Tooltip("已保存")
		}
		iconButton(c, iconFilesSave, "save file", "保存到打开时的机器与路径", !w.dirty() || w.saving || w.document.revision == "", a.saveFilesDocument)
		iconButton(c, iconTrash, "discard file", "丢弃草稿并重新加载；随后继续待完成的切换", !w.dirty() || w.saving, a.discardFilesDocument)
	})
	if w.next != nil {
		ui.Row(c).Padding(4, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(13).TextColor(t.Warning).Tooltip("当前文件未保存：保存或丢弃后继续，或取消切换")
			path := w.next.file
			if path == "" {
				path = w.next.dir
			}
			ui.Text(c, path).FontSize(12).SingleLine().Grow(1).Tooltip(w.next.target.on + ":" + path)
			iconButton(c, iconEsc, "cancel file navigation", "取消切换并保留草稿", w.saving, func() { w.next = nil })
		})
	}
	if w.saveErr != "" {
		ui.Text(c, w.saveErr).FontSize(12).TextColor(t.Danger).Padding(4, 10).Tooltip(w.saveErr).Label("files save error")
	}
}

func (a *App) filesWorkspaceView(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	ui.Row(c).Padding(6, 8).Gap(4).AlignItems(ui.Center).Children(func() {
		mode := iconFile
		tip := "文件名/相对路径搜索；点击切换为内容搜索"
		if w.content {
			mode, tip = iconHash, "项目内容搜索（UTF-8，单文件 ≤128 KiB）；点击切换为文件名搜索"
		}
		iconButton(c, mode, "files search mode", tip, w.searching, func() { w.content = !w.content; w.searched = false; w.hits = nil; w.searchErr = "" })
		in := ui.TextInput(c, &w.query).Grow(1).FontSize(12).Label("files search").Placeholder("搜索")
		if in.Changed() {
			w.searchSeq++
			w.searching, w.searched = false, false
			w.hits, w.searchErr = nil, ""
		}
		if in.Submitted() {
			a.searchFiles()
		}
		iconButton(c, iconSearch, "search files", "搜索项目：忽略大小写的字面子串", w.searching || strings.TrimSpace(w.query) == "", a.searchFiles)
		iconButton(c, iconFolder, "files browse", "返回目录", false, func() { w.searchSeq++; w.searching = false; w.searched = false; w.searchErr = "" })
	})
	ui.Row(c).Grow(1).FillWidth().Label("files workspace").Children(func() {
		width := min(float32(220), a.inspectorWidth(c)*0.34)
		ui.Column(c).Width(width).Shrink(0).FillHeight().BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Label("files navigation").Children(func() {
			if w.searched {
				a.filesSearchResults(c)
			} else {
				a.filesNavigation(c)
			}
		})
		ui.Column(c).Grow(1).FillHeight().Label("files document").Children(func() {
			switch {
			case a.files.loading:
				a.spinner(c, "files document loading", t.TextMuted)
			case a.files.data.err != "":
				a.filesErrorState(c)
			case a.files.req.file == "":
				ui.Column(c).Grow(1).Center().Children(func() { ui.Icon(c, iconFile).FontSize(24).TextColor(t.TextMuted) })
			case w.document.revision == "":
				a.filesPreviewView(c)
			default:
				ui.Column(c).Key(struct {
					Target filesTarget
					Path   string
				}{w.document.target, w.document.path}).Grow(1).FillWidth().Padding(6).Children(func() {
					in := ui.TextArea(c, &w.document.text).Grow(1).FillWidth().ReadOnly(w.saving).Font("monospace").FontSize(12).Label("files editor")
					if w.jumpPath == w.document.path && w.jumpLine > 0 {
						start, end := filesLineSelection(w.document.text, w.jumpLine)
						in.SetTextSelection(start, end).Focus()
						w.jumpLine = 0
					}
				})
			}
		})
	})
}

func filesLineSelection(text string, line int) (int, int) {
	start := 0
	for n := 1; n < line; n++ {
		i := strings.IndexByte(text[start:], '\n')
		if i < 0 {
			break
		}
		start += i + 1
	}
	end := strings.IndexByte(text[start:], '\n')
	if end < 0 {
		end = len(text) - start
	}
	return utf8.RuneCountInString(text[:start]), utf8.RuneCountInString(text[:start+end])
}

func (a *App) filesNavigation(c *ui.Context) {
	w := &a.files.workspace
	data := a.files.navigation
	if a.files.req.file == "" && !a.files.loading && a.files.data.err == "" {
		data = a.files.data
	}
	if data.dir == "" {
		return
	}
	rows := make([]filesListRow, 0, len(data.entries)+1)
	if up, ok := filesUpPath(a.files.req.target.root, data.dir); ok {
		rows = append(rows, filesListRow{name: "..", path: up, dir: true})
	}
	for _, entry := range data.entries {
		rows = append(rows, filesListRow{name: entry.Name, dir: entry.Dir, path: filepath.Join(data.dir, entry.Name)})
	}
	w.nav.Selected = &w.navSelected
	w.nav.Key = func(i int) any { return rows[i].path }
	list := ui.List(c, &w.nav, len(rows), func(i int) { pathEntryRow(c, rows[i].name, rows[i].dir, true) }).Grow(1).FillWidth()
	if list.Submitted() && w.navSelected >= 0 && w.navSelected < len(rows) {
		row := rows[w.navSelected]
		if row.dir {
			a.beginFilesRequest(a.files.req.target, row.path, "")
		} else {
			a.beginFilesRequest(a.files.req.target, "", row.path)
		}
	}
}

func (a *App) filesSearchResults(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	ui.Row(c).Padding(4, 6).Gap(4).AlignItems(ui.Center).Children(func() {
		if w.searching {
			a.spinner(c, "files searching", t.TextMuted)
		}
		ui.Text(c, fmt.Sprintf("%d", len(w.hits))).FontSize(12).Grow(1).Tooltip("搜索结果数")
		if w.limited || w.skipped > 0 {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).Tooltip(fmt.Sprintf("搜索上限：5000 文件 / 16 MiB / 200 结果；已跳过 %d 个文件；忽略 .git、node_modules、vendor、.venv、dist、build", w.skipped))
		}
		iconButton(c, iconUp, "previous file result", "上一个结果", len(w.hits) == 0, func() {
			index := w.selected - 1
			if index < 0 {
				index = len(w.hits) - 1
			}
			a.openFilesHit(index)
			w.results.ScrollTo(w.selected, ui.Center)
		})
		iconButton(c, iconDown, "next file result", "下一个结果", len(w.hits) == 0, func() { a.openFilesHit((w.selected + 1) % len(w.hits)); w.results.ScrollTo(w.selected, ui.Center) })
	})
	if w.searchErr != "" {
		ui.Text(c, w.searchErr).FontSize(12).TextColor(t.Danger).Tooltip(w.searchErr)
		return
	}
	w.results.Selected = &w.selected
	w.results.Key = func(i int) any { return fmt.Sprintf("%s:%d", w.hits[i].Path, w.hits[i].Line) }
	list := ui.List(c, &w.results, len(w.hits), func(i int) {
		hit := w.hits[i]
		ui.Column(c).Padding(5, 6).Gap(3).FillWidth().Label(fmt.Sprintf("file result %d", i)).Tooltip(hit.Name + "\n" + hit.Snippet).Children(func() {
			name := hit.Name
			if hit.Line > 0 {
				name = fmt.Sprintf("%s:%d", name, hit.Line)
			}
			ui.Text(c, name).FontSize(12).SingleLine()
			if hit.Snippet != "" {
				ui.Text(c, hit.Snippet).FontSize(12).SingleLine()
			}
		})
	}).Grow(1).FillWidth()
	if list.Submitted() {
		a.openFilesHit(w.selected)
	}
}
