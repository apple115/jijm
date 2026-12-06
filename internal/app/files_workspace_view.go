package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	jui "jijm/internal/ui"
)

type filesEditorViewState struct {
	state *editor.State
}

type filesWorkspaceViewState struct {
	results ui.ListState
}

func (w *filesWorkspaceViewState) scrollResultsTop() {
	w.results.ScrollTo(0, ui.Start)
}

var iconFilesSave = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h12l4 4v12a2 2 0 0 1-2 2Z"/><path d="M7 3v6h10V3M7 21v-8h10v8"/></svg>`)

// filesNotices shows the draft that holds navigation and a failed save,
// under the document bar where the draft lives.
func (a *App) filesNotices(c *ui.Context) {
	w, t := &a.files.workspace, c.Theme()
	if a.files.notice != "" {
		ui.Row(c).Padding(5, 12).Gap(6).AlignItems(ui.Center).Label("files notice").Children(func() {
			ui.Icon(c, jui.IconSearch).FontSize(12).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, a.files.notice).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
				SingleLine().Grow(1).MinWidth(0).Tooltip(a.files.notice)
		})
	}
	if w.next != nil {
		ui.Row(c).Padding(5, 12).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, jui.IconAlert).FontSize(13).TextColor(t.Warning).Tooltip("当前文件未保存：保存或丢弃后继续，或取消切换")
			path := w.next.file
			if path == "" {
				path = w.next.dir
			}
			ui.Text(c, path).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1).MinWidth(0).Tooltip(w.next.target.On + ":" + path)
			filesIconButton(c, jui.IconEsc, "cancel file navigation", "取消切换并保留草稿", w.saving, func() { w.next = nil })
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
		ui.Icon(c, jui.IconAlert).FontSize(13).TextColor(t.Warning).Tooltip("未保存的修改将被丢弃")
		ui.Text(c, "丢弃未保存的修改？").FontSize(textSize(textInterface, 0)).TextColor(t.Text).
			SingleLine().Grow(1).MinWidth(0)
		actionButton(c, actionNeutral, "取消", "cancel file discard", "保留草稿", false, a.cancelFilesDiscard).AutoFocus()
		actionButton(c, actionDanger, "丢弃", "confirm file discard", "丢弃草稿并重新加载", false, a.confirmFilesDiscard)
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
		if language := limnEditorLanguage(path); language != nil {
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
