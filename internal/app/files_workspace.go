package app

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/host"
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
	document                     filesDocument
	saving                       bool
	saveErr                      string
	discardPrompt                *filesDiscardPrompt
	next                         *filesRequest
	query                        string
	searching, searched, limited bool
	searchSeq, skipped           int
	searchErr                    string
	hits                         []filesHit
	selected                     int
	// resultRow is the chosen row of the search page's list. Group headers
	// are rows too, so it is not the hit index selected holds.
	resultRow int
	results   ui.ListState
	jumpPath  string
	jumpLine  int
	// editor is the code view of the open document; focusSearch asks the
	// next frame to put the keyboard in the search field, and searchWide
	// says whether this frame laid the search row out.
	editor      filesEditor
	focusSearch bool
	searchWide  bool
	// markdownSource shows a Markdown document's source instead of its
	// rendered preview. A request with a line starts here, so the line
	// jump still reaches the editor.
	markdownSource bool
	// markdownAnchor is the heading a preview link scrolled to, and the
	// version asks the view to scroll there again for a repeated click.
	markdownAnchor        string
	markdownAnchorVersion uint64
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
	// Writing is a host capability, not a per-panel exception: a remote tab
	// never reaches this machine's filesystem.
	if !a.filesCanWrite() {
		w.saveErr = "远端 host 的文件只读"
		return
	}
	if len(doc.text) > filesEditLimit || !utf8.ValidString(doc.text) || strings.ContainsRune(doc.text, 0) {
		w.saveErr = "仅支持不含 NUL、128 KiB 以内的 UTF-8 文本"
		return
	}
	source, ok := a.filesSourceFor(doc.target)
	if !ok {
		w.saveErr = "hc 未连接"
		return
	}
	rel, ok := filesHostRel(doc.target.root, doc.path)
	if !ok || rel == "" {
		w.saveErr = "路径不在项目内"
		return
	}
	w.saving, w.saveErr = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), filesTimeout)
		defer cancel()
		reply, err := source.files.Save(ctx, source.ref, rel, doc.text, doc.revision)
		a.submit(func() { a.applyFilesSave(doc, reply, err) })
	}()
}

func (a *App) applyFilesSave(doc filesDocument, reply host.FilesSaveResult, err error) {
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
	// This version's host protocol has no search RPC, and a search must
	// never run here for a remote target.
	if isRemoteFilesTarget(a.files.req.target) {
		return
	}
	a.files.notice = ""
	w.searchSeq++
	seq, target, client := w.searchSeq, a.files.req.target, a.filesClient()
	op := filesOperation{Op: "search", Query: w.query}
	w.searching, w.searched, w.searchErr, w.hits = true, true, "", nil
	w.selected, w.resultRow = -1, -1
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
	w.selected, w.resultRow = -1, -1
	w.results.ScrollTo(0, ui.Start)
}

func (a *App) openFilesHit(index int) {
	w := &a.files.workspace
	if index < 0 || index >= len(w.hits) {
		return
	}
	hit := w.hits[index]
	w.selected, w.jumpPath, w.jumpLine = index, hit.Path, hit.Line
	// A chosen result leaves the results for the file it names, so the jump
	// shows in the one-page panel; the query stays in the field for another
	// search, and the breadcrumb and up return to browsing.
	w.searched, w.searching = false, false
	if hit.Path == w.document.path {
		// A line hit shows the source as a fresh open with a line would.
		w.markdownSource = hit.Line > 0
		return
	}
	a.beginFilesNavigation(filesRequest{
		target: a.files.req.target, file: hit.Path, line: hit.Line,
		link: a.files.req.link, git: a.filesGitBinding(a.files.req.target),
	})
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
			ui.Text(c, state+" · "+host).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().
				Grow(1).MinWidth(0).Tooltip(w.document.path)
		})
		if a.files.req.diff == nil && filesMarkdownPath(w.document.path) {
			if w.markdownSource {
				filesIconButton(c, iconEye, "files markdown preview", "预览", false, func() {
					w.markdownSource = false
				})
			} else {
				filesIconButton(c, iconCode, "files markdown source", "源码", false, func() {
					w.markdownSource = true
				})
			}
		}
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
	if a.files.notice != "" {
		ui.Row(c).Padding(5, 12).Gap(6).AlignItems(ui.Center).Label("files notice").Children(func() {
			ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, a.files.notice).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
				SingleLine().Grow(1).MinWidth(0).Tooltip(a.files.notice)
		})
	}
	if w.next != nil {
		ui.Row(c).Padding(5, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(13).TextColor(t.Warning).Tooltip("当前文件未保存：保存或丢弃后继续，或取消切换")
			path := w.next.file
			if path == "" {
				path = w.next.dir
			}
			ui.Text(c, path).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1).MinWidth(0).Tooltip(w.next.target.on + ":" + path)
			filesIconButton(c, iconEsc, "cancel file navigation", "取消切换并保留草稿", w.saving, func() { w.next = nil })
		})
	}
	if w.saveErr != "" {
		ui.Text(c, w.saveErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).Padding(5, 12).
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
		ui.Text(c, "丢弃未保存的修改？").FontSize(textSize(textInterface, 0)).TextColor(t.Text).
			SingleLine().Grow(1).MinWidth(0)
		actionButton(c, actionNeutral, "取消", "cancel file discard", "保留草稿", false, a.cancelFilesDiscard).AutoFocus()
		actionButton(c, actionDanger, "丢弃", "confirm file discard", "丢弃草稿并重新加载", false, a.confirmFilesDiscard)
	})
}

// filesSearchRow is the artboard's search band: the field and the shortcut
// that reaches it. One query returns both name matches and content matches,
// so a person never has to know which mode to pick first.
func (a *App) filesSearchRow(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	ui.Row(c).Height(49).FillWidth().Padding(0, 14).Gap(6).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("files search row").Children(func() {
		// A washi field: the sand of a filled control, no border, no glyph.
		ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 10).Gap(7).AlignItems(ui.Center).
			Radius(6).Background(t.SurfaceHover).Label("files search field").Children(func() {
			in := ui.TextInputBase(c, &w.query).Grow(1).MinWidth(0).FontSize(textSize(textInterface, 0)).
				Label("files search").Placeholder("搜索文件名或内容").TextColor(t.Text).
				Tooltip("匹配文件名；同时扫描 UTF-8 文本内容（单文件 ≤128 KiB）")
			if w.focusSearch {
				in.Focus()
				w.focusSearch = false
			}
			if in.Changed() {
				a.files.notice = ""
				w.searchSeq++
				w.searching, w.searched = false, false
				w.hits, w.searchErr = nil, ""
				w.selected, w.resultRow = -1, -1
			}
			if in.Submitted() {
				a.searchFiles()
			}
			ui.Text(c, "⌘F").Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(inkTertiaryColor(t)).Shrink(0)
		})
	})
}

// filesWorkspaceView is the one page inside the Files panel: the open
// document's bar and notices, then the search results, the directory, or
// the document filling the whole width. There is no side-by-side tree; the
// breadcrumb and up move between levels.
func (a *App) filesWorkspaceView(c *ui.Context) {
	w := &a.files.workspace
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Label("files workspace").Children(func() {
		a.filesDocumentBar(c)
		a.filesNotices(c)
		if w.searched {
			a.filesSearchResults(c)
			return
		}
		switch {
		case a.files.loading:
			a.filesLoadingView(c)
		case a.files.data.err != "":
			a.filesErrorState(c)
		case a.files.req.file == "":
			a.filesDirectoryPage(c)
		case w.document.revision == "":
			a.filesPreviewView(c)
		default:
			a.filesDocumentView(c)
		}
	})
}

// filesDocumentView is the editable document: the rendered Markdown view
// or the code editor, with its status line.
func (a *App) filesDocumentView(c *ui.Context) {
	w := &a.files.workspace
	if filesMarkdownPath(w.document.path) && !w.markdownSource {
		a.filesMarkdownView(c, w.document.path, w.document.text)
	} else {
		a.filesEditorView(c, w.document.path, w.document.text, false, "files editor")
	}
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
			Font:           ui.Font{Family: "monospace", Size: textSize(textCode, 0)},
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

// filesSearchRow is one row of the search page: a file's group head, or
// one hit under it. hit is the index into filesWorkspace.hits.
type filesSearchRow struct {
	header bool
	key    any
	name   string
	path   string
	count  int
	hit    int
}

// filesSearchRows groups the hits by file in the order the search found
// them: a head per file, then its hits. The head counts every hit the file
// has, and the rows stay stable while the hits do not change.
func filesSearchRows(hits []filesHit, root string) []filesSearchRow {
	rows := make([]filesSearchRow, 0, len(hits))
	head := map[string]int{}
	counts := map[string]int{}
	for i, hit := range hits {
		name := hit.Name
		if name == "" {
			name = filesRelativePath(root, hit.Path)
		}
		at, ok := head[hit.Path]
		if !ok {
			at = len(rows)
			head[hit.Path] = at
			rows = append(rows, filesSearchRow{
				header: true,
				key:    "group:" + hit.Path,
				name:   name,
				path:   hit.Path,
			})
		}
		if rows[at].name == "" {
			rows[at].name = name
		}
		counts[hit.Path]++
		rows = append(rows, filesSearchRow{
			key:  fmt.Sprintf("%s:%d:%d", hit.Path, hit.Line, i),
			name: name,
			path: hit.Path,
			hit:  i,
		})
	}
	for path, count := range counts {
		rows[head[path]].count = count
	}
	return rows
}

// filesRowForHit is the list row showing hit, or -1.
func filesRowForHit(rows []filesSearchRow, hit int) int {
	if hit < 0 {
		return -1
	}
	for i := range rows {
		if !rows[i].header && rows[i].hit == hit {
			return i
		}
	}
	return -1
}

// filesMatchPattern is the case-insensitive pattern that tints a snippet's
// matched text, or nil when the query has nothing to find.
func filesMatchPattern(query string) *regexp.Regexp {
	if strings.TrimSpace(query) == "" {
		return nil
	}
	return regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
}

// filesSnippetSpans styles a hit's line: the mono snippet in the muted text
// color with the matched text tinted by the accent's soft wash, as the
// artboard highlights it.
func filesSnippetSpans(t *ui.Theme, snippet string, pattern *regexp.Regexp) []ui.Span {
	base := ui.Span{Font: "monospace", Size: textSize(textCode, 0), Color: t.TextMuted}
	if snippet == "" {
		return nil
	}
	if pattern == nil {
		base.Text = snippet
		return []ui.Span{base}
	}
	locs := pattern.FindAllStringIndex(snippet, -1)
	if len(locs) == 0 {
		base.Text = snippet
		return []ui.Span{base}
	}
	spans := make([]ui.Span, 0, len(locs)*2+1)
	last := 0
	for _, loc := range locs {
		if loc[0] > last {
			plain := base
			plain.Text = snippet[last:loc[0]]
			spans = append(spans, plain)
		}
		match := base
		match.Text = snippet[loc[0]:loc[1]]
		match.Color = t.Text
		match.Background = t.Accent.Alpha(0.18)
		match.Radius = 3
		spans = append(spans, match)
		last = loc[1]
	}
	if last < len(snippet) {
		plain := base
		plain.Text = snippet[last:]
		spans = append(spans, plain)
	}
	return spans
}

// filesSearchGroupHead names one file of the results with how many hits it
// holds. The List pins it over the file's hits as they scroll.
func filesSearchGroupHead(c *ui.Context, row filesSearchRow, t *ui.Theme) {
	ui.Row(c).FillWidth().Height(30).Padding(0, 14).Gap(7).AlignItems(ui.Center).
		Background(t.Surface).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Label("file result group " + row.name).Tooltip(row.path).Children(func() {
		ui.Icon(c, iconFile).FontSize(13).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, row.name).Font("monospace").FontSize(textSize(textCode, -0.5)).TextColor(t.Text).
			SingleLine().Grow(1).MinWidth(0)
		ui.Text(c, fmt.Sprintf("%d", row.count)).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(t.TextMuted).Shrink(0).Tooltip("该文件的匹配数")
	})
}

// filesSearchHitRow is one hit under its file's head: the line number at
// the right edge of a gutter, then the snippet with the match tinted.
func filesSearchHitRow(c *ui.Context, row filesSearchRow, hit filesHit, selected bool, pattern *regexp.Regexp, t *ui.Theme) {
	line := ""
	lineColor := t.TextMuted.Alpha(0.75)
	if hit.Line > 0 {
		line = fmt.Sprintf("%d", hit.Line)
	}
	if selected {
		lineColor = t.Accent
	}
	snippet := hit.Snippet
	if snippet == "" {
		snippet = row.name
	}
	label := "file result " + row.name
	if hit.Line > 0 {
		label = fmt.Sprintf("file result %s:%d", row.name, hit.Line)
	}
	ui.Row(c).FillWidth().Height(28).AlignItems(ui.Center).Label(label).
		Tooltip(hit.Name + "\n" + hit.Snippet).Children(func() {
		if selected {
			ui.Box(c).Width(2).FillHeight().Background(t.Accent).Shrink(0)
		}
		ui.Row(c).Grow(1).FillHeight().Padding(0, 8).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, -1)).TextColor(lineColor).
				Width(42).TextAlign(ui.End).Shrink(0)
			ui.RichText(c, filesSnippetSpans(t, snippet, pattern)...).SingleLine().
				Grow(1).MinWidth(0)
		})
	})
}

// filesSearchResults is the search page: the head with its count and
// stepping controls, then the hits grouped by file, full width. The group
// heads are the List's headers, so the keys move through hits only.
func (a *App) filesSearchResults(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Label("files search page").Children(func() {
		ui.Row(c).Height(30).FillWidth().Padding(0, 14).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
			Label("files search results head").Children(func() {
			ui.Text(c, "搜索结果").FontSize(textSize(textInterface, -0.5)).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, fmt.Sprintf("%d", len(w.hits))).Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(t.TextMuted).Shrink(0).Tooltip("搜索结果数")
			if w.searching {
				a.spinner(c, "files searching", t.TextMuted)
			}
			if w.limited {
				ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).Tooltip("搜索上限：5000 文件 / 16 MiB / 200 结果；忽略 .git、node_modules、vendor、.venv、dist、build")
			}
			ui.Spacer(c)
			filesIconButton(c, iconUp, "previous file result", "上一个结果", len(w.hits) == 0, func() {
				index := w.selected - 1
				if index < 0 {
					index = len(w.hits) - 1
				}
				a.openFilesHit(index)
			})
			filesIconButton(c, iconDown, "next file result", "下一个结果", len(w.hits) == 0, func() {
				a.openFilesHit((w.selected + 1) % len(w.hits))
			})
			filesIconButton(c, iconFolder, "files browse", "返回目录", w.searching, func() {
				w.searchSeq++
				w.searching, w.searched, w.searchErr = false, false, ""
				w.selected, w.resultRow = -1, -1
				// A search begun from a file returns to that file's
				// directory; one begun while browsing only hides itself.
				// A fallback's candidate page has no listing behind it, so
				// hiding it loads the chat root it searched.
				if a.files.req.file != "" {
					a.beginFilesRequest(a.files.req.target, a.filesCurrentDir(), "")
				} else if a.files.data.dir == "" && a.files.req.dir != "" {
					a.beginFilesRequest(a.files.req.target, a.files.req.dir, "")
				}
			})
		})
		if w.searchErr != "" {
			ui.Text(c, w.searchErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).Padding(6, 14).
				Tooltip(w.searchErr)
			return
		}
		if len(w.hits) == 0 {
			ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
				ui.Icon(c, iconSearch).FontSize(22).TextColor(t.TextMuted)
				message := "没有匹配结果"
				if w.searching {
					message = "正在搜索…"
				}
				ui.Text(c, message).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
			return
		}
		rows := filesSearchRows(w.hits, a.files.req.target.root)
		if w.resultRow < 0 || w.resultRow >= len(rows) || rows[w.resultRow].header {
			w.resultRow = filesRowForHit(rows, w.selected)
		}
		if w.results.Selected == nil {
			w.results.Selected = &w.resultRow
		}
		w.results.Key = func(i int) any { return rows[i].key }
		w.results.Header = func(i int) bool { return rows[i].header }
		row := w.resultRow
		pattern := filesMatchPattern(w.query)
		var list ui.Element
		ui.Themed(c, filesListAppearance(t)).Grow(1).FillWidth().MinHeight(0).Children(func() {
			list = ui.List(c, &w.results, len(rows), func(i int) {
				if rows[i].header {
					filesSearchGroupHead(c, rows[i], t)
					return
				}
				filesSearchHitRow(c, rows[i], w.hits[rows[i].hit], i == row, pattern, t)
			}).Grow(1).FillWidth()
		})
		if list.Submitted() && w.resultRow >= 0 && w.resultRow < len(rows) && !rows[w.resultRow].header {
			a.openFilesHit(rows[w.resultRow].hit)
			return
		}
		// The keys moved the List's choice; the hit it lands on is the
		// selection the stepping controls continue from.
		if w.resultRow >= 0 && w.resultRow < len(rows) && !rows[w.resultRow].header {
			w.selected = rows[w.resultRow].hit
		} else {
			w.selected = -1
		}
	})
}
