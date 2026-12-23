package app

import (
	"errors"

	s "github.com/egoist/mygo/style"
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
	// chosen holds the path of the row the list chose, "" for none.
	chosen *ui.Signal[string]
}

func (a *App) filesEmptyState() {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8), s.Padding(0, jui.Space24)).Children(func() {
		ui.Icon(jui.IconFolder).Style(s.FontSize(26), s.TextColor(s.Palette.TextMuted)).
			Label("no files target").Tooltip("选择一个运行或项目")
		ui.Text("文件").Style(s.FontSize(textSize(textInterface, 1)), s.TextColor(s.Palette.Text)).Tooltip("选择一个运行或项目")
		ui.Text("选择一个运行或项目").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
	})
}

func (a *App) filesErrorState() {
	ui.Row().Style(s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space12), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		ui.Text(a.files.data.err).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.Grow(1)).Tooltip(a.files.data.err)
		jui.IconButton(jui.IconRefresh, "retry files", "重试", false, a.retryFiles)
	})
}

func filesListRowsEqual(x, y []filesListRow) bool {
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// filesListBody draws the directory head and the listing. While loading
// the rows stay visible but submits are ignored, so a slow read cannot be
// raced by a click on the old directory.
func (a *App) filesListBody(loading bool) {
	t := ui.Current().Theme()
	rows := selFunc(a, a.filesRows, filesListRowsEqual)
	empty := sel(a, func() bool { return len(a.filesRows()) == 0 })
	ui.Show(empty, func() {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
			ui.Icon(jui.IconFolder).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Tooltip("空目录")
			ui.Text("空目录").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		})
	}, func() {
		a.filesListing(t, rows, loading)
	})
}

// filesListing is the quiet caption and the directory rows: one list keyed
// by the row's path, so the place and the choice follow the path rather than
// the row's number as listings change.
func (a *App) filesListing(t *ui.Theme, rows *ui.Memo[[]filesListRow], loading bool) {
	if a.files.chosen == nil {
		a.files.chosen = ui.NewSignal("")
	}
	selected := a.files.chosen
	scrollTop := sel(a, func() bool { return a.files.scrollTop })
	a.files.builtRows = 0
	var list *ui.ListElement[filesListRow, string]
	ui.Themed(filesListAppearance(t)).Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
		list = ui.List(rows, func(row filesListRow) string { return row.path }, func(row filesListRow, r ui.ListRow) {
			a.files.builtRows++
			path := row.path
			filesRow(row, func() bool { return selected.Get() == path }, t)
		}).Style(s.Grow(1), s.Width(s.Fill)).
			Header(func(row filesListRow) bool { return row.caption }).
			Select(selected).
			OnActivate(func(row filesListRow) {
				if a.files.loading {
					return
				}
				a.activateFilesRow(row)
				a.publishUI()
			})
	})
	ui.Watch(func() bool { return scrollTop.Get() }, func(v, _ bool) {
		if !v {
			return
		}
		selected.Set("")
		list.ScrollTo(0, s.Start)
		a.files.scrollTop = false
	})
}

// filesLoadingView keeps the previous listing visible under a loading row.
// A first read, or a file preview, has no listing to keep and shows only
// the loading sentence.
func (a *App) filesLoadingView() {
	withRows := sel(a, func() bool {
		data := a.files.data
		return data.file == "" && data.dir != "" && data.err == ""
	})
	label := sel(a, func() string {
		if a.files.req.file != "" {
			return "正在读取文件…"
		}
		return "正在读取目录…"
	})
	tip := sel(a, func() string {
		path := a.files.req.dir
		if a.files.req.file != "" {
			path = a.files.req.file
		}
		return a.files.req.target.On + ":" + path
	})
	ui.Show(withRows, func() {
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
			ui.Row().Style(s.Height(28), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				a.spinner("files loading", s.Palette.TextMuted)
				ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Tooltip(tip)
			})
			a.filesListBody(true)
		})
	}, func() {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
			a.spinner("files loading", s.Palette.TextMuted)
			ui.Text("正在读取…").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
		})
	})
}

func (a *App) filesPreviewView() {
	image := selFunc(a, func() ui.ImageSource { return a.files.data.image }, func(x, y ui.ImageSource) bool { return x == y })
	binary := sel(a, func() bool { return a.files.data.binary })
	imageErr := sel(a, func() string { return a.files.data.imageErr })
	sizeLabel := sel(a, func() string { return formatBytes(a.files.data.size) })
	textOf := func() string {
		data := a.files.data
		text := data.text
		if a.files.workspace.document.path == data.file {
			text = a.files.workspace.document.text
		}
		return text
	}
	emptyText := sel(a, func() bool { return textOf() == "" })
	markdownPreview := sel(a, func() bool {
		return filesMarkdownPath(a.files.data.file) && !a.files.workspace.markdownSource
	})
	ui.Show(func() bool { return image.Get() != nil }, func() {
		ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Padding(jui.Space12)).Children(func() {
			ui.Image(image).Fit(ui.Contain).Style(s.Width(s.Fill), s.Grow(1), s.Radius(jui.RadiusXS)).Label("image preview")
		})
	}, func() {
		ui.Show(binary, func() {
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
				ui.Icon(jui.IconFile).Style(s.FontSize(26), s.TextColor(s.Palette.TextMuted)).
					Tooltip("二进制文件（含 NUL 字节）")
				ui.Text(sizeLabel).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(s.Palette.
					TextMuted))
				ui.Show(func() bool { return imageErr.Get() != "" }, func() {
					ui.Text(imageErr).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger)).
						Tooltip(imageErr)
				})
			})
		}, func() {
			ui.Show(emptyText, func() {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
					ui.Icon(jui.IconFile).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Tooltip("空文件")
					ui.Text("空文件").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				})
			}, func() {
				ui.Show(markdownPreview, func() {
					a.filesMarkdownView(a.files.data.file, textOf)
					a.filesStatusBar(func() string { return a.files.data.file }, textOf)
				}, func() {
					a.filesEditorView(func() string { return a.files.data.file }, textOf, true, "files preview")
					a.filesStatusBar(func() string { return a.files.data.file }, textOf)
				})
			})
		})
	})
}
