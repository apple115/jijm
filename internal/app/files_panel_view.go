package app

import (
	"errors"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type filesDataViewState struct {
	// image is the decoded picture of an image file.
	image ui.ImageSource
}

func (d *filesDataViewState) setImageBytes(raw []byte) string {
	src, err := decodePicture(raw)
	if err != nil {
		if errors.Is(err, errImagePixels) {
			return errImagePixels.Error()
		}
		return "无法解码图片"
	}
	d.image = src
	return ""
}

type filesPanelViewState struct {
	// list is the Files list's place and choice.
	list ui.ListState
}

func (a *App) filesEmptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, jui.IconFolder).FontSize(26).TextColor(t.TextMuted).
			Label("no files target").Tooltip("选择一个运行或项目")
		ui.Text(c, "文件").FontSize(textSize(textInterface, 1)).TextColor(t.Text).Tooltip("选择一个运行或项目")
		ui.Text(c, "选择一个运行或项目").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func (a *App) filesErrorState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, a.files.data.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.files.data.err)
		jui.IconButton(c, jui.IconRefresh, "retry files", "重试", false, a.retryFiles)
	})
}

// filesListBody draws the directory head and the listing. While loading
// the rows stay visible but submits are ignored, so a slow read cannot be
// raced by a click on the old directory.
func (a *App) filesListBody(c *ui.Context, loading bool) {
	t := c.Theme()
	rows := a.filesRows()
	if len(rows) == 0 {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, jui.IconFolder).FontSize(24).TextColor(t.TextMuted).Tooltip("空目录")
			ui.Text(c, "空目录").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		return
	}
	a.files.list.Key = func(i int) any { return rows[i].path }
	// The quiet caption heads the files: it stays above them while they
	// scroll and the keyboard steps over it, as a section head should.
	a.files.list.Header = func(i int) bool { return rows[i].caption }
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
		}).Grow(1).FillWidth()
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
				ui.Text(c, label).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
					SingleLine().Tooltip(a.files.req.target.On + ":" + path)
			})
			a.filesListBody(c, true)
		})
		return
	}
	ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
		a.spinner(c, "files loading", t.TextMuted)
		ui.Text(c, "正在读取…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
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
			ui.Icon(c, jui.IconFile).FontSize(26).TextColor(t.TextMuted).
				Tooltip("二进制文件（含 NUL 字节）")
			ui.Text(c, formatBytes(data.size)).Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(t.TextMuted)
			if data.imageErr != "" {
				ui.Text(c, data.imageErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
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
			ui.Icon(c, jui.IconFile).FontSize(24).TextColor(t.TextMuted).Tooltip("空文件")
			ui.Text(c, "空文件").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		return
	}
	if filesMarkdownPath(data.file) && !a.files.workspace.markdownSource {
		a.filesMarkdownView(c, data.file, text)
		filesStatusBar(c, data.file, text)
		return
	}
	a.filesEditorView(c, data.file, text, true, "files preview")
	filesStatusBar(c, data.file, text)
}
