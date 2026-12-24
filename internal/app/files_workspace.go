package app

import (
	"context"
	"strings"
	"unicode/utf8"

	"jijm/internal/host"
)

type filesDocument struct {
	target                         filesTarget
	path, original, text, revision string
}

type filesEditorKey struct {
	path     string
	readOnly bool
	dark     bool
}

type filesEditor struct {
	filesEditorViewState
	key     filesEditorKey
	text    string
	version uint64
}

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

	resultRow int
	filesWorkspaceViewState
	jumpPath string
	jumpLine int

	editor      filesEditor
	focusSearch bool
	searchWide  bool

	markdownSource bool

	markdownAnchor        string
	markdownAnchorVersion uint64
}

func (w *filesWorkspace) dirty() bool { return w.document.text != w.document.original }

func (a *App) saveFilesDocument() {
	w := &a.files.workspace
	doc := w.document
	if w.saving || !w.dirty() || doc.revision == "" {
		return
	}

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

type filesSearchRow struct {
	header bool
	key    any
	name   string
	path   string
	count  int
	hit    int
}
