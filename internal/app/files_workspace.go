package app

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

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
	filesEditorViewState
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
	filesWorkspaceViewState
	jumpPath string
	jumpLine int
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
	rel, ok := filesHostRel(doc.target.Root, doc.path)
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
	if next.target.Root == "" {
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
	w.scrollResultsTop()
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
