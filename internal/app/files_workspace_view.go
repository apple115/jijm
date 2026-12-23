package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	jui "jijm/internal/ui"
)

type filesEditorViewState struct {
	state *editor.State
}

type filesWorkspaceViewState struct {
	// markdownView is the preview on screen, so a repeated link to the same
	// heading scrolls there again.
	markdownView *markdown.ViewElement
}

func (w *filesWorkspaceViewState) scrollResultsTop() {}

var iconFilesSave = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h12l4 4v12a2 2 0 0 1-2 2Z"/><path d="M7 3v6h10V3M7 21v-8h10v8"/></svg>`)

// filesNotices shows the draft that holds navigation and a failed save,
// under the document bar where the draft lives.
func (a *App) filesNotices() {
	w := &a.files.workspace
	notice := sel(a, func() string { return a.files.notice })
	ui.Show(func() bool { return notice.Get() != "" }, func() {
		ui.Row().Style(jui.BannerMotion(), s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Label("files notice").Children(func() {
			ui.Icon(jui.IconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(notice).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(notice)
		})
	})
	hasNext := sel(a, func() bool { return w.next != nil })
	nextPath := sel(a, func() string {
		if w.next == nil {
			return ""
		}
		if w.next.file != "" {
			return w.next.file
		}
		return w.next.dir
	})
	nextTip := sel(a, func() string {
		if w.next == nil {
			return ""
		}
		path := w.next.file
		if path == "" {
			path = w.next.dir
		}
		return w.next.target.On + ":" + path
	})
	ui.Show(hasNext, func() {
		ui.Row().Style(s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconAlert).Style(s.FontSize(13), s.TextColor(s.Palette.Warning)).Tooltip("当前文件未保存：保存或丢弃后继续，或取消切换")
			ui.Text(nextPath).Style(s.FontSize(textSize(textInterface, 0)), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(nextTip)
			filesIconButton(jui.IconEsc, "cancel file navigation", "取消切换并保留草稿", w.saving, func() {
				w.next = nil
				a.publishUI()
			})
		})
	})
	saveErr := sel(a, func() string { return a.files.workspace.saveErr })
	ui.Show(func() bool { return saveErr.Get() != "" }, func() {
		ui.Text(saveErr).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Padding(jui.Space4, jui.Space12)).
			Tooltip(saveErr).Label("files save error")
	})
	showPrompt := sel(a, func() bool {
		p := w.discardPrompt
		return p != nil && p.matches(w.document) && w.dirty() && !w.saving
	})
	ui.Show(showPrompt, func() {
		a.filesDiscardConfirm()
	})
}

// filesDiscardConfirm is the dirty buffer's discard question in the shared
// destructive treatment: a neutral cancel that takes the initial focus,
// then the filled danger action.
func (a *App) filesDiscardConfirm() {
	ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space4, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).
		Label("files discard confirm").Children(func() {
		ui.Icon(jui.IconAlert).Style(s.FontSize(13), s.TextColor(s.Palette.Warning)).Tooltip("未保存的修改将被丢弃")
		ui.Text("丢弃未保存的修改？").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		actionButton(actionNeutral, "取消", "cancel file discard", "", false, a.cancelFilesDiscard).AutoFocus()
		actionButton(actionDanger, "丢弃", "confirm file discard", "丢弃草稿并重新加载", false, a.confirmFilesDiscard)
	})
}

// filesDocumentKey names the document a view shows: a different path, or the
// source view instead of the rendered one, starts it over.
type filesDocumentKey struct {
	path   string
	source bool
}

// filesDocumentView is the editable document: the rendered Markdown view
// or the code editor, with its status line.
func (a *App) filesDocumentView() {
	w := &a.files.workspace
	key := sel(a, func() filesDocumentKey {
		return filesDocumentKey{path: w.document.path, source: w.markdownSource}
	})
	ui.DynamicOn(key.Get, func(k filesDocumentKey) {
		doc := func() string { return a.files.workspace.document.text }
		path := func() string { return a.files.workspace.document.path }
		if filesMarkdownPath(k.path) && !k.source {
			a.filesMarkdownView(k.path, doc)
		} else {
			a.filesEditorView(path, doc, false, "files editor")
		}
		a.filesStatusBar(path, doc)
	})
}

// filesEditorView shows path's text in the code editor, read-only for a
// preview. An editable document's buffer flows back into the draft.
func (a *App) filesEditorView(path func() string, text func() string, readOnly bool, label string) {
	key := sel(a, func() filesEditorKey {
		return filesEditorKey{path: path(), readOnly: readOnly, dark: ui.Current().Theme().Dark}
	})
	ui.DynamicOn(key.Get, func(k filesEditorKey) {
		a.filesEditorMount(k, text, label)
	})
}

func (a *App) filesEditorMount(key filesEditorKey, text func() string, label string) {
	c := ui.Current()
	t := c.Theme()
	w := &a.files.workspace
	es := &w.editor
	incoming := filesLF(text())
	st := &editor.State{
		Buffer:         editor.NewBuffer(text()),
		ReadOnly:       key.readOnly,
		LineNumbers:    editor.LineNumbersOn,
		NoFolding:      true,
		NoIndentGuides: true,
		NoActiveLine:   true,
		Font:           editor.Font{Family: "monospace", Size: textSize(textCode, 0)},
		Label:          label,
		Theme:          filesEditorTheme(t),
		OnInput:        a.filesEditorKeys,
	}
	if language := limnEditorLanguage(key.path); language != nil {
		st.Buffer.SetLanguage(language)
	}
	es.state, es.key, es.text = st, key, incoming
	es.version = st.Buffer.Version()
	editor.View(st).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	ui.OnFrame(func(ui.Frame) bool {
		if !key.readOnly {
			if v := st.Buffer.Version(); v != es.version {
				w.document.text = filesEditorText(st)
				es.text = filesLF(w.document.text)
				es.version = v
				a.publishUI()
			}
		}
		if in := filesLF(text()); in != es.text {
			// A discard or a reload replaced the text under the editor; the
			// buffer follows the draft.
			st.Buffer.Reset(text())
			es.text = in
			es.version = st.Buffer.Version()
		}
		// A save locks the draft, as the text area did, so the bytes sent are
		// the bytes on screen.
		if ro := key.readOnly || w.saving; st.ReadOnly != ro {
			st.ReadOnly = ro
			st.Refresh()
		}
		if w.jumpPath == key.path && w.jumpLine > 0 {
			start, end := filesLineOffsets(filesLF(text()), w.jumpLine)
			st.Select(start, end)
			st.ScrollTo(max(0, w.jumpLine-1))
			w.jumpLine = 0
			a.publishUI()
		}
		return true
	})
}

// filesEditorKeys gives the editor's Cmd-F to the Files search field rather
// than its own find bar, as the artboard's shortcut promises.
func (a *App) filesEditorKeys(ev editor.InputEvent) bool {
	if a.files.workspace.searchWide && ev.Kind == editor.InputKeyDown && ev.Mods == ui.Cmd && ev.Key == ui.KeyF {
		a.files.workspace.focusSearch = true
		a.publishUI()
		return true
	}
	return false
}
