package app

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/egoist/mygo/ui"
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

// filesPanelView is the Files tab: one full-width page at a time, the
// header and search row above it. Every action is a glyph with a tooltip;
// paths and names are data.
func (a *App) filesPanelView(c *ui.Context) {
	// The remote tab follows the live link: a first sighting starts a read,
	// an offline link drops the claim, and a returning link reloads once.
	a.syncRemotePanels()
	if a.remoteFilesActive() {
		// One disabled state for the whole panel: an older host or a host
		// that does not serve Files is not probed feature by feature.
		if a.hostNeedsUpgrade() {
			a.filesDisabledState(c, "host 版本过旧",
				"对方主机的 jijm 版本过旧，升级后才能使用文件面板")
			return
		}
		if a.filesDomainMissing() {
			a.filesDisabledState(c, "该主机未提供文件", "对方主机没有提供文件面板")
			return
		}
	}
	a.files.workspace.searchWide = true
	panel := ui.Column(c).Grow(1).FillWidth().MinHeight(0).Label("files panel").Children(func() {
		a.filesHeader(c)
		if a.files.data.diff != nil && a.files.data.err == "" && !a.files.loading {
			a.filesDocumentBar(c)
			a.filesNotices(c)
			a.chatFileDiffView(c)
			return
		}
		if a.files.req.target.Root == "" {
			a.filesDocumentBar(c)
			a.filesNotices(c)
			a.filesEmptyState(c)
			return
		}
		if !a.remoteFilesActive() {
			// The host protocol has no search RPC in this version; a remote
			// project keeps the list and the preview only.
			a.filesSearchRow(c)
		}
		a.filesWorkspaceView(c)
	})
	// Cmd-F reaches the Files search on every page. The editor takes it
	// first and sets the same flag.
	if panel.Shortcut(ui.Cmd, ui.KeyF) && !a.remoteFilesActive() {
		a.files.workspace.focusSearch = true
	}
}

func (a *App) filesHeader(c *ui.Context) {
	t := c.Theme()
	target := a.files.req.target

	ui.Row(c).Label("files panel header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 16).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		a.filesBreadcrumb(c)
		if a.files.loading {
			a.spinner(c, "files", t.TextMuted)
		}
		if a.files.data.truncated {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).
				Tooltip(filesTruncationTip())
		}
		if n := len(a.files.data.entries); n > 0 && a.files.data.file == "" {
			ui.Text(c, strconv.Itoa(n)+" 项").Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
		}
		if !a.filesCanWrite() {
			a.remoteReadOnlyBadge(c, "files remote read-only",
				"远端 host 的文件只读；搜索与写入在这里不可用")
		}
		upReason := ""
		refreshReason := ""
		switch {
		case target.Root == "":
			upReason, refreshReason = "选择一个运行或项目", "选择一个运行或项目"
		case a.files.loading:
			upReason, refreshReason = "正在加载", "正在加载"
		case !a.filesCanGoUp():
			upReason = "已在根目录"
		}
		filesIconButtonReason(c, iconUp, "files up", "上级目录", upReason,
			target.Root == "" || !a.filesCanGoUp() || a.files.loading, a.filesUp)
		filesIconButtonReason(c, iconRefresh, "refresh files", "刷新", refreshReason,
			target.Root == "" || a.files.loading, a.retryFiles)
	})
}

// filesTruncationTip derives the preview limit from the constant that
// actually truncates the read.
func filesTruncationTip() string {
	return fmt.Sprintf("只读预览：超过 %d KiB", filesPreviewLimit/1024)
}

// filesDisabledState is the one body a host-bound Files tab draws when the
// host cannot serve it: an older interface, or a host without the domain.
func (a *App) filesDisabledState(c *ui.Context, title, hint string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, iconFolder).FontSize(26).TextColor(t.TextMuted).Label("files disabled").Tooltip(hint)
		ui.Text(c, title).FontSize(13).TextColor(t.Text).Tooltip(hint)
		if hint != "" {
			ui.Text(c, hint).FontSize(12).TextColor(t.TextMuted).Tooltip(hint)
		}
	})
}

func (a *App) filesEmptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, iconFolder).FontSize(26).TextColor(t.TextMuted).
			Label("no files target").Tooltip("选择一个运行或项目")
		ui.Text(c, "文件").FontSize(textSize(textInterface, 1)).TextColor(t.Text).Tooltip("选择一个运行或项目")
		ui.Text(c, "选择一个运行或项目").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func (a *App) filesErrorState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, a.files.data.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.files.data.err)
		iconButton(c, iconRefresh, "retry files", "重试", false, a.retryFiles)
	})
}

// filesDirectoryPage is the directory page: the current directory's head,
// then its rows filling the whole panel width.
func (a *App) filesDirectoryPage(c *ui.Context) {
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Label("files directory").Children(func() {
		a.filesListBody(c, false)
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
			ui.Icon(c, iconFolder).FontSize(24).TextColor(t.TextMuted).Tooltip("空目录")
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
			ui.Icon(c, iconFile).FontSize(26).TextColor(t.TextMuted).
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
			ui.Icon(c, iconFile).FontSize(24).TextColor(t.TextMuted).Tooltip("空文件")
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
