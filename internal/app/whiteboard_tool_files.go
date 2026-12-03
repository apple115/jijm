package app

import (
	"context"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/host"
)

type whiteboardFilesTool struct {
	target whiteboardFilesTarget
	submit func(func())
	ctx    context.Context
	cancel context.CancelFunc
	closed bool

	seq     int
	loading bool
	err     string
	data    filesData

	editor   filesEditor
	jumpLine int
}

func (f *whiteboardFilesTool) open(target whiteboardFilesTarget, submit func(func())) {
	if f.cancel != nil {
		f.cancel()
	}
	f.ctx, f.cancel = context.WithCancel(context.Background())
	f.closed = false
	f.target = target
	f.submit = submit
	f.load()
}

func (f *whiteboardFilesTool) close() {
	f.closed = true
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
}

func (f *whiteboardFilesTool) load() {
	if f.closed || f.target.Files == nil {
		return
	}
	f.seq++
	seq := f.seq
	f.loading = true
	f.err = ""
	target, ctx, submit := f.target, f.ctx, f.submit
	whiteboardToolRun(submit, func() {
		runCtx, cancel := context.WithTimeout(ctx, filesTimeout)
		defer cancel()
		res, err := target.Files.Read(runCtx, target.Ref, target.Rel)
		whiteboardToolSubmit(submit, func() { f.applyLoad(seq, res, err) })
	})
}

func (f *whiteboardFilesTool) applyLoad(seq int, res host.FilesReadResult, err error) {
	if f.closed || seq != f.seq {
		return
	}
	f.loading = false
	if err != nil {
		f.err = err.Error()
		f.data = filesData{file: f.target.Path, err: f.err}
		return
	}
	f.err = ""
	f.data = filesData{
		file: f.target.Path, text: res.Text, size: int(res.Size),
		binary: res.Binary, truncated: res.Truncated, revision: res.Revision,
	}
	if res.Image {
		f.data = previewImageResult(f.target.Path, res)
	}
	f.jumpLine = f.target.Line
}

func (f *whiteboardFilesTool) view(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		f.viewBar(c)
		switch {
		case f.err != "":
			f.viewError(c)
		case f.loading && f.data.text == "" && f.data.image == nil:
			ui.Row(c).Padding(10, 12).Children(func() {
				ui.Text(c, "正在读取文件…").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
			})
		case f.data.image != nil:
			ui.Column(c).Grow(1).FillWidth().Padding(10).Children(func() {
				ui.Image(c, f.data.image).FillWidth().Grow(1).Fit(ui.Contain).
					Radius(4).Label("whiteboard files image")
			})
		case f.data.binary:
			f.viewBinary(c)
		case f.data.text == "":
			f.viewEmpty(c)
		default:
			f.viewEditor(c)
			filesStatusBar(c, f.target.Path, f.data.text)
		}
	})
}

func (f *whiteboardFilesTool) viewBar(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(24).Shrink(0).Padding(0, 10).Gap(6).
		AlignItems(ui.Center).Children(func() {
		ui.Text(c, "只读").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Shrink(0)
		if f.data.size > 0 {
			ui.Text(c, formatBytes(f.data.size)).Font("monospace").
				FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).Shrink(0)
		}
		if f.data.truncated {
			ui.Text(c, "已截断").FontSize(textSize(textInterface, -1.5)).
				TextColor(t.Warning).Shrink(0)
		}
		ui.Spacer(c)
		if f.loading {
			ui.Text(c, "读取中…").FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).Shrink(0)
		}
		whiteboardToolAction(c, iconRefresh, "whiteboard files refresh", "刷新", f.load)
	})
}

func (f *whiteboardFilesTool) viewEditor(c *ui.Context) {
	t := c.Theme()
	es := &f.editor
	key := filesEditorKey{path: f.target.Path, readOnly: true, dark: t.Dark}
	incoming := filesLF(f.data.text)
	if es.state == nil || es.key != key {
		st := &editor.State{
			Buffer:         editor.NewBuffer(incoming),
			ReadOnly:       true,
			LineNumbers:    editor.LineNumbersOn,
			NoFolding:      true,
			NoIndentGuides: true,
			NoActiveLine:   true,
			Font:           ui.Font{Family: "monospace", Size: textSize(textCode, 0)},
			Label:          "whiteboard files preview",
			Theme:          filesEditorTheme(t),
		}
		if language := limnEditorLanguage(f.target.Path); language != nil {
			st.Buffer.SetLanguage(language)
		}
		es.state, es.key, es.text = st, key, incoming
		es.version = st.Buffer.Version()
	} else if es.text != incoming {
		es.state.Buffer.Reset(incoming)
		es.text = incoming
		es.version = es.state.Buffer.Version()
	}
	st := es.state
	if f.jumpLine > 0 {
		start, end := filesLineOffsets(incoming, f.jumpLine)
		st.Select(start, end)
		st.ScrollTo(max(0, f.jumpLine-1))
		f.jumpLine = 0
	}
	editor.View(c, st).Grow(1).FillWidth().MinHeight(0)
}

func (f *whiteboardFilesTool) viewBinary(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
		ui.Icon(c, iconFile).FontSize(26).TextColor(t.TextMuted)
		ui.Text(c, "二进制文件").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		if f.data.imageErr != "" {
			ui.Text(c, f.data.imageErr).FontSize(textSize(textInterface, -1)).TextColor(t.Danger)
		}
	})
}

func (f *whiteboardFilesTool) viewEmpty(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
		ui.Icon(c, iconFile).FontSize(24).TextColor(t.TextMuted)
		ui.Text(c, "空文件").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func (f *whiteboardFilesTool) viewError(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(4).Padding(8, 10).Children(func() {
		ui.Text(c, f.err).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(t.Danger).Selectable().FillWidth()
		whiteboardToolAction(c, iconRefresh, "whiteboard files retry", "重试", f.load)
	})
}
