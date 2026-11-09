package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type filesDocument struct {
	target                         filesTarget
	path, original, text, revision string
}

// filesEditorKey names the document an editor shows. A different path, a
// read-only preview, or another appearance starts the editor over.
type filesEditorKey struct {
	path     string
	readOnly bool
	dark     bool
}

// filesEditor is the code editor of the open document and the text it last
// handed the app, so external changes (discard, reload) reset the buffer and
// its own edits flow back into the draft.
type filesEditor struct {
	state   *editor.State
	key     filesEditorKey
	text    string
	version uint64
}

// filesDiscardPrompt is a dirty discard waiting for its confirmation. It
// names the document it was asked about, so a save, a reload, or another
// file retires a question that no longer applies.
type filesDiscardPrompt struct {
	target   filesTarget
	path     string
	revision string
}

func (p *filesDiscardPrompt) matches(doc filesDocument) bool {
	return p != nil && p.target == doc.target && p.path == doc.path && p.revision == doc.revision
}

type filesWorkspace struct {
	document                              filesDocument
	saving                                bool
	saveErr                               string
	discardPrompt                         *filesDiscardPrompt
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
	// treeOpen keeps the navigation column while viewing a file. Browsing
	// a directory always shows it; a file preview keeps it away until the
	// person asks for it, and the choice lasts for the session.
	treeOpen bool
	// editor is the code view of the open document; focusSearch asks the
	// next frame to put the keyboard in the search field, and searchWide
	// says whether this frame laid the search row out.
	editor      filesEditor
	focusSearch bool
	searchWide  bool
}

func (w *filesWorkspace) dirty() bool { return w.document.text != w.document.original }

// filesSaveReason says why Save cannot run now. A disabled glyph hides its
// own tooltip, so the document bar carries this reason instead.
func filesSaveReason(w *filesWorkspace) string {
	switch {
	case w.saving:
		return "正在保存"
	case w.document.revision == "":
		return "只读文件"
	case !w.dirty():
		return "没有未保存的修改"
	}
	return ""
}

func filesDiscardReason(w *filesWorkspace) string {
	switch {
	case w.saving:
		return "正在保存"
	case !w.dirty():
		return "没有可丢弃的修改"
	}
	return ""
}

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
	w.discardPrompt = nil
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

// requestFilesDiscard is the document bar's trash control: a dirty buffer
// asks before it loses work, a clean one has nothing to ask about.
func (a *App) requestFilesDiscard() {
	w := &a.files.workspace
	if w.saving || w.discardPrompt.matches(w.document) {
		return
	}
	if !w.dirty() {
		a.discardFilesDocument()
		return
	}
	w.discardPrompt = &filesDiscardPrompt{
		target:   w.document.target,
		path:     w.document.path,
		revision: w.document.revision,
	}
}

func (a *App) cancelFilesDiscard() {
	a.files.workspace.discardPrompt = nil
}

func (a *App) confirmFilesDiscard() {
	a.files.workspace.discardPrompt = nil
	a.discardFilesDocument()
}

func (a *App) discardFilesDocument() {
	w := &a.files.workspace
	if w.saving {
		return
	}
	w.discardPrompt = nil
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
	// Results live in the navigation column; a query asks for that column
	// rather than searching into a hidden pane.
	w.treeOpen = true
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
	host := w.document.target.on
	if host == "" {
		host = "local"
	}
	ui.Row(c).Height(34).FillWidth().Padding(0, 12).Gap(6).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("files document bar").Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
			state := "已保存"
			switch {
			case w.saving:
				a.spinner(c, "files saving", t.Accent)
				state = "保存中"
			case w.dirty():
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Warning).Label("files unsaved").Tooltip("未保存")
				state = "未保存"
			case w.document.revision == "":
				ui.Icon(c, iconLock).FontSize(12).TextColor(t.TextMuted).Label("files read only").Tooltip("只读")
				state = "只读"
			default:
				ui.Icon(c, iconCheck).FontSize(12).TextColor(t.Success).Label("files saved").Tooltip("已保存")
			}
			ui.Text(c, state+" · "+host).FontSize(12).TextColor(t.TextMuted).SingleLine().
				Grow(1).MinWidth(0).Tooltip(w.document.path)
		})
		filesIconButtonReason(c, iconFilesSave, "save file", "保存到打开时的机器与路径",
			filesSaveReason(w), !w.dirty() || w.saving || w.document.revision == "", a.saveFilesDocument)
		filesIconButtonReason(c, iconTrash, "discard file", "丢弃草稿并重新加载；随后继续待完成的切换",
			filesDiscardReason(w), !w.dirty() || w.saving, a.requestFilesDiscard)
	})
}

// filesNotices shows the draft that holds navigation and a failed save,
// under the document bar where the draft lives.
func (a *App) filesNotices(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	if w.next != nil {
		ui.Row(c).Padding(5, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(13).TextColor(t.Warning).Tooltip("当前文件未保存：保存或丢弃后继续，或取消切换")
			path := w.next.file
			if path == "" {
				path = w.next.dir
			}
			ui.Text(c, path).FontSize(12).SingleLine().Grow(1).MinWidth(0).Tooltip(w.next.target.on + ":" + path)
			filesIconButton(c, iconEsc, "cancel file navigation", "取消切换并保留草稿", w.saving, func() { w.next = nil })
		})
	}
	if w.saveErr != "" {
		ui.Text(c, w.saveErr).FontSize(12).TextColor(t.Danger).Padding(5, 12).
			Tooltip(w.saveErr).Label("files save error")
	}
	if w.discardPrompt != nil && (!w.discardPrompt.matches(w.document) || !w.dirty() || w.saving) {
		// The document was saved, reloaded, or replaced under the
		// question; it no longer applies.
		w.discardPrompt = nil
	}
	if w.discardPrompt != nil {
		a.filesDiscardConfirm(c)
	}
}

// filesDiscardConfirm is the dirty buffer's discard question in the shared
// destructive treatment: a neutral cancel that takes the initial focus,
// then the filled danger action.
func (a *App) filesDiscardConfirm(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Padding(5, 12).Gap(6).AlignItems(ui.Center).
		Label("files discard confirm").Children(func() {
		ui.Icon(c, iconAlert).FontSize(13).TextColor(t.Warning).Tooltip("未保存的修改将被丢弃")
		ui.Text(c, "丢弃未保存的修改？").FontSize(12).TextColor(t.Text).
			SingleLine().Grow(1).MinWidth(0)
		actionButton(c, actionNeutral, "取消", "cancel file discard", "保留草稿", false, a.cancelFilesDiscard).AutoFocus()
		actionButton(c, actionDanger, "丢弃", "confirm file discard", "丢弃草稿并重新加载", false, a.confirmFilesDiscard)
	})
}

// filesSearchRow is the artboard's search band: a mode chip, the field, and
// the shortcut that reaches it.
func (a *App) filesSearchRow(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	mode, modeTip, placeholder := iconFile, "文件名/相对路径搜索；点击切换为内容搜索", "搜索文件名或内容"
	if w.content {
		mode, modeTip, placeholder = iconHash, "项目内容搜索（UTF-8，单文件 ≤128 KiB）；点击切换为文件名搜索", "搜索文件内容"
	}
	ui.Row(c).Height(36).FillWidth().Padding(0, 10).Gap(6).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("files search row").Children(func() {
		b := ui.ButtonBase(c).Height(24).Padding(0, 6).Radius(5).Gap(3).
			AlignItems(ui.Center).Label("files search mode").Tooltip(modeTip).
			Disabled(w.searching).Children(func() {
			ui.Icon(c, mode).FontSize(12).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, filesSearchModeLabel(w.content)).FontSize(11).
				TextColor(t.TextMuted).Shrink(0)
		})
		if w.searching {
			b.Opacity(0.35)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			w.content = !w.content
			w.searched, w.hits, w.searchErr = false, nil, ""
		}
		ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 8).Gap(7).AlignItems(ui.Center).
			BorderWidth(0.5).BorderColor(t.Border).Radius(6).
			Background(raisedSurface(t)).Label("files search field").Children(func() {
			ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Shrink(0)
			in := ui.TextInputBase(c, &w.query).Grow(1).MinWidth(0).FontSize(12).
				Label("files search").Placeholder(placeholder).TextColor(t.Text)
			if w.focusSearch {
				in.Focus()
				w.focusSearch = false
			}
			if in.Changed() {
				w.searchSeq++
				w.searching, w.searched = false, false
				w.hits, w.searchErr = nil, ""
			}
			if in.Submitted() {
				a.searchFiles()
			}
			ui.Text(c, "⌘F").Font("monospace").FontSize(10.5).TextColor(t.TextMuted).
				Padding(1, 4).Radius(4).Background(t.Surface).
				BorderWidth(0.5).BorderColor(t.Border).Shrink(0)
		})
		// A file preview keeps the tree away; this control brings it back
		// for this and every later file in the session.
		if a.files.req.file != "" {
			a.filesTreeToggle(c)
		}
	})
}

// filesTreeToggle shows or hides the navigation column beside a document.
// Browsing a directory always keeps the column, so the control appears only
// while a file is in view.
func (a *App) filesTreeToggle(c *ui.Context) {
	w := &a.files.workspace
	tip := "显示文件树"
	if w.treeOpen {
		tip = "隐藏文件树"
	}
	filesIconButton(c, iconPanelRight, "files tree toggle", tip, false, func() {
		w.treeOpen = !w.treeOpen
	})
}

func filesSearchModeLabel(content bool) string {
	if content {
		return "内容"
	}
	return "文件名"
}

// filesTreeVisible says whether this frame shows the navigation column:
// browsing a directory does, viewing a file only once the person asked.
func (a *App) filesTreeVisible() bool {
	return a.files.req.file == "" || a.files.workspace.treeOpen
}

func (a *App) filesWorkspaceView(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	ui.Row(c).Grow(1).FillWidth().MinHeight(0).Label("files workspace").Children(func() {
		if a.filesTreeVisible() {
			ui.Column(c).Width(232).Shrink(0).FillHeight().Padding(8).
				BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Label("files navigation").Children(func() {
				if w.searched {
					a.filesSearchResults(c)
				} else {
					a.filesNavigation(c)
				}
			})
		}
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Label("files document").Children(func() {
			a.filesDocumentBar(c)
			a.filesNotices(c)
			switch {
			case a.files.loading:
				ui.Row(c).Padding(8, 12).Gap(6).AlignItems(ui.Center).Children(func() {
					a.spinner(c, "files document loading", t.TextMuted)
					ui.Text(c, "正在读取…").FontSize(12).TextColor(t.TextMuted)
				})
			case a.files.data.err != "":
				a.filesErrorState(c)
			case a.files.req.file == "":
				ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
					ui.Icon(c, iconFile).FontSize(24).TextColor(t.TextMuted)
					ui.Text(c, "选择一个文件").FontSize(12).TextColor(t.TextMuted)
				})
			case w.document.revision == "":
				a.filesPreviewView(c)
			default:
				a.filesDocumentView(c)
			}
		})
	})
}

// filesDocumentView is the editable document: the code editor with its
// status line.
func (a *App) filesDocumentView(c *ui.Context) {
	w := &a.files.workspace
	a.filesEditorView(c, w.document.path, w.document.text, false, "files editor")
	filesStatusBar(c, w.document.path, w.document.text)
}

// filesEditorView shows path's text in the code editor, read-only for a
// preview. An editable document's buffer flows back into the draft.
func (a *App) filesEditorView(c *ui.Context, path, text string, readOnly bool, label string) {
	w, t := &a.files.workspace, c.Theme()
	es := &w.editor
	key := filesEditorKey{path: path, readOnly: readOnly, dark: t.Dark}
	incoming := filesLF(text)
	if es.state == nil || es.key != key {
		st := &editor.State{
			Buffer:         editor.NewBuffer(text),
			ReadOnly:       readOnly,
			LineNumbers:    editor.LineNumbersOn,
			NoFolding:      true,
			NoIndentGuides: true,
			NoActiveLine:   true,
			Font:           ui.Font{Family: "monospace", Size: 12},
			Label:          label,
			Theme:          filesEditorTheme(t),
			OnInput:        a.filesEditorKeys,
		}
		if language := editor.LanguageFor(path); language != nil {
			st.Buffer.SetLanguage(language)
		}
		es.state, es.key, es.text = st, key, incoming
		es.version = st.Buffer.Version()
	} else if es.text != incoming {
		// A discard or a reload replaced the text under the editor; the
		// buffer follows the draft.
		es.state.Buffer.Reset(text)
		es.text = incoming
		es.version = es.state.Buffer.Version()
	}
	st := es.state
	// A save locks the draft, as the text area did, so the bytes sent are
	// the bytes on screen.
	st.ReadOnly = readOnly || w.saving
	if w.jumpPath == path && w.jumpLine > 0 {
		start, end := filesLineOffsets(incoming, w.jumpLine)
		st.Select(start, end)
		st.ScrollTo(max(0, w.jumpLine-1))
		w.jumpLine = 0
	}
	editor.View(c, st).Grow(1).FillWidth().MinHeight(0)
	if !readOnly {
		if v := st.Buffer.Version(); v != es.version {
			w.document.text = filesEditorText(st)
			es.text = filesLF(w.document.text)
			es.version = v
		}
	}
}

// filesEditorKeys gives the editor's Cmd-F to the Files search field rather
// than its own find bar, as the artboard's shortcut promises.
func (a *App) filesEditorKeys(ev ui.InputEvent) bool {
	if a.files.workspace.searchWide && ev.Kind == ui.InputKeyDown && ev.Mods == ui.Cmd && ev.Key == ui.KeyF {
		a.files.workspace.focusSearch = true
		return true
	}
	return false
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
	w, t := &a.files.workspace, c.Theme()
	data := a.files.navigation
	if a.files.req.file == "" && !a.files.loading && a.files.data.err == "" {
		data = a.files.data
	}
	if data.dir == "" {
		if a.files.loading {
			ui.Text(c, "正在读取…").FontSize(12).TextColor(t.TextMuted).Padding(8, 8)
		}
		return
	}
	filesNavHead(c, a.files.req.target.root, data.dir, len(data.entries))
	rows := make([]filesListRow, 0, len(data.entries)+1)
	if up, ok := filesUpPath(a.files.req.target.root, data.dir); ok {
		rows = append(rows, filesListRow{name: "..", path: up, dir: true, up: true})
	}
	for _, entry := range data.entries {
		rows = append(rows, filesListRow{name: entry.Name, dir: entry.Dir, path: filepath.Join(data.dir, entry.Name)})
	}
	if len(rows) == 0 {
		ui.Text(c, "空目录").FontSize(12).TextColor(t.TextMuted).Padding(8, 8)
		return
	}
	w.nav.Selected = &w.navSelected
	w.nav.Key = func(i int) any { return rows[i].path }
	selected := w.navSelected
	var list ui.Element
	ui.Themed(c, filesListAppearance(t)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		list = ui.List(c, &w.nav, len(rows), func(i int) {
			filesRow(c, rows[i], i == selected, t)
		}).Grow(1).FillWidth().Gap(1)
	})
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
	ui.Row(c).Height(24).Padding(0, 8).Gap(6).AlignItems(ui.Center).
		Label("files search results head").Children(func() {
		ui.Text(c, "搜索结果").FontSize(11).FontWeight(600).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, fmt.Sprintf("%d", len(w.hits))).Font("monospace").FontSize(11).
			TextColor(t.TextMuted).Shrink(0).Tooltip("搜索结果数")
		if w.searching {
			a.spinner(c, "files searching", t.TextMuted)
		}
		if w.limited || w.skipped > 0 {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).Tooltip(fmt.Sprintf("搜索上限：5000 文件 / 16 MiB / 200 结果；已跳过 %d 个文件；忽略 .git、node_modules、vendor、.venv、dist、build", w.skipped))
		}
		ui.Spacer(c)
		filesIconButton(c, iconUp, "previous file result", "上一个结果", len(w.hits) == 0, func() {
			index := w.selected - 1
			if index < 0 {
				index = len(w.hits) - 1
			}
			a.openFilesHit(index)
			w.results.ScrollTo(w.selected, ui.Center)
		})
		filesIconButton(c, iconDown, "next file result", "下一个结果", len(w.hits) == 0, func() {
			a.openFilesHit((w.selected + 1) % len(w.hits))
			w.results.ScrollTo(w.selected, ui.Center)
		})
		filesIconButton(c, iconFolder, "files browse", "返回目录", w.searching, func() {
			w.searchSeq++
			w.searching, w.searched, w.searchErr = false, false, ""
		})
	})
	if w.searchErr != "" {
		ui.Text(c, w.searchErr).FontSize(12).TextColor(t.Danger).Padding(6, 8).
			Tooltip(w.searchErr)
		return
	}
	w.results.Selected = &w.selected
	w.results.Key = func(i int) any { return fmt.Sprintf("%s:%d", w.hits[i].Path, w.hits[i].Line) }
	var list ui.Element
	ui.Themed(c, filesListAppearance(t)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		list = ui.List(c, &w.results, len(w.hits), func(i int) {
			hit := w.hits[i]
			ui.Column(c).Padding(5, 8).Gap(2).FillWidth().
				Label(fmt.Sprintf("file result %d", i)).
				Tooltip(hit.Name + "\n" + hit.Snippet).Children(func() {
				name := hit.Name
				if hit.Line > 0 {
					name = fmt.Sprintf("%s:%d", name, hit.Line)
				}
				ui.Text(c, name).FontSize(12).SingleLine()
				if hit.Snippet != "" {
					ui.Text(c, hit.Snippet).FontSize(11).TextColor(t.TextMuted).SingleLine()
				}
			})
		}).Grow(1).FillWidth().Gap(1)
	})
	if list.Submitted() {
		a.openFilesHit(w.selected)
	}
}
