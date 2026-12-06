package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// projectMemoryPanelView is the inspector's read-only Project memory tab.
// Wide shows the file list beside the document; narrow drills from the
// list into one document with a Back control.
func (a *App) projectMemoryPanelView(c *ui.Context) {
	a.syncProjectMemoryPanel()
	m := &a.projectMemory
	target, hasProject := a.projectMemoryTarget()
	a.projectMemoryHeader(c, target, hasProject)
	jui.Hairline(c, c.Theme().Border, false)
	switch {
	case !hasProject:
		projectMemoryNotice(c, jui.IconMemory, "选择一个项目", "项目记忆跟随当前选中的项目")
		return
	case m.data.err != "" && len(m.data.entries) == 0 && !m.loading:
		a.projectMemoryError(c)
		return
	case m.data.empty:
		projectMemoryNotice(c, jui.IconMemory, "这个项目还没有记忆", "MEMORY.md 和 *.md 文件会显示在这里")
		return
	case m.loading && len(m.data.entries) == 0 && m.data.file == "":
		t := c.Theme()
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			a.spinner(c, "project memory loading", t.TextMuted)
			ui.Text(c, "正在读取项目记忆…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		return
	}
	if a.inspectorWide(c) {
		a.projectMemoryWideView(c)
		return
	}
	a.projectMemoryNarrowView(c)
}

// projectMemoryHeader names the page and carries the file total beside the
// refresh, the design's one 42 DIP row. The machine and directory the read
// follows ride the title's tooltip instead of a second row.
func (a *App) projectMemoryHeader(c *ui.Context, target projectMemoryTarget, hasProject bool) {
	m := &a.projectMemory
	t := c.Theme()
	where := "选择一个项目"
	if hasProject {
		dir := m.data.dir
		if dir == "" {
			dir = target.path
		}
		where = projectMemoryHost(target) + ":" + dir
	}
	ui.Row(c).Label("project memory header").Description(where).Gap(7).Height(jui.InspectorHeaderHeight).Padding(0, 16).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Text(c, "项目记忆").FontSize(textSize(textInterface, 0)).FontWeight(600).
			SingleLine().Shrink(0).Tooltip(where)
		ui.Text(c, "· memory").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().Shrink(0).Tooltip(where)
		ui.Spacer(c)
		if hasProject && len(m.data.entries) > 0 {
			ui.Text(c, strconv.Itoa(len(m.data.entries))+" 文件").Font("monospace").
				FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).SingleLine().Shrink(0)
		}
		if m.loading {
			a.spinner(c, "project memory", t.TextMuted)
		}
		if m.data.truncated {
			ui.Icon(c, jui.IconAlert).FontSize(11).TextColor(t.Warning).
				Tooltip(projectMemoryTruncationTip())
		}
		reason := ""
		switch {
		case !hasProject:
			reason = "选择一个项目"
		case m.loading:
			reason = "正在加载"
		}
		filesIconButtonReason(c, jui.IconRefresh, "refresh project memory", "刷新", reason,
			!hasProject || m.loading, a.refreshProjectMemory)
	})
}

func (a *App) projectMemoryError(c *ui.Context) {
	t := c.Theme()
	text := a.projectMemory.data.err
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).Grow(1).MinWidth(0).Tooltip(text)
		jui.IconButton(c, jui.IconRefresh, "retry project memory", "重试", false, a.retryProjectMemory)
	})
}

func projectMemoryNotice(c *ui.Context, ic *ui.SVG, title, detail string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, ic).FontSize(26).TextColor(t.TextMuted)
		ui.Text(c, title).FontSize(textSize(textInterface, 1)).TextColor(t.Text)
		ui.Text(c, detail).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func (a *App) projectMemoryWideView(c *ui.Context) {
	t := c.Theme()
	width := a.inspectorWidth(c)
	// The design keeps the file index a fixed 190 of the 516 DIP panel.
	list := min(float32(190), width*.38)
	ui.Row(c).Gap(0).Grow(1).MinHeight(0).Children(func() {
		ui.Scroll(c).Width(list).AlignSelf(ui.Stretch).Children(func() { a.projectMemoryList(c) })
		jui.Hairline(c, t.Border, true)
		ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).AlignSelf(ui.Stretch).
			Children(func() { a.projectMemoryDocument(c) })
	})
}

func (a *App) projectMemoryNarrowView(c *ui.Context) {
	m := &a.projectMemory
	if m.showList || len(m.data.entries) == 0 {
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().
			Children(func() { a.projectMemoryList(c) })
		return
	}
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Padding(2, 8).Children(func() {
		ui.Row(c).Padding(0, 0, 2, 0).Shrink(0).Children(func() {
			jui.IconButton(c, jui.IconArrowLeft, "memory back", "返回列表", false, func() {
				m.showList = true
			})
		})
		a.projectMemoryDocument(c)
	})
}

func projectMemoryEmptyLine(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(c.Theme().TextMuted).Padding(3, 8)
}

// projectMemoryList draws the pages of the index directory: name and size,
// the index first. A row chooses the document.
func (a *App) projectMemoryList(c *ui.Context) {
	m := &a.projectMemory
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(2).Padding(10, 10).Children(func() {
		if len(m.data.entries) == 0 {
			projectMemoryEmptyLine(c, "还没有记忆文件")
		}
		for _, entry := range m.data.entries {
			name := entry.name
			selected := m.selected == name
			height := float32(24)
			if selected {
				height = 26
			}
			row := ui.ButtonBase(c).FillWidth().Height(height).Padding(0, 8).Radius(4).
				Label("memory file " + name).Tooltip(name)
			if selected {
				row.Background(t.SurfaceHover)
			} else if row.Hovered() {
				row.Background(t.Surface)
			}
			row.Children(func() {
				ui.Text(c, name).Font("monospace").FontSize(textSize(textCode, -2)).
					TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
				if selected {
					ui.Text(c, formatBytes(int(entry.size))).Font("monospace").
						FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).Shrink(0)
				}
			})
			if row.Clicked() {
				a.openProjectMemoryFile(name)
			}
		}
	})
}

// projectMemoryDocument is the read-only body: the file's name and size,
// then its text as sent. No Markdown is rendered; line breaks and the
// truncation note stay visible.
func (a *App) projectMemoryDocument(c *ui.Context) {
	m := &a.projectMemory
	t := c.Theme()
	name := m.data.file
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Label("project memory document").
		Padding(14, 15, 0, 15).Children(func() {
		ui.Row(c).Height(26).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, name).FontSize(textSize(textInterface, 0)).FontWeight(600).SingleLine().
				Grow(1).MinWidth(0).Tooltip(name)
			if m.loading {
				a.spinner(c, "project memory file", t.TextMuted)
			}
			if m.data.truncated {
				ui.Icon(c, jui.IconAlert).FontSize(11).TextColor(t.Warning).
					Tooltip(projectMemoryTruncationTip())
			}
			if m.data.size > 0 {
				ui.Text(c, formatBytes(int(m.data.size))).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(t.TextMuted).Shrink(0)
			}
		})
		switch {
		case m.data.err != "":
			ui.Row(c).Gap(6).Padding(6, 2).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
				ui.Text(c, m.data.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
					Grow(1).MinWidth(0).Tooltip(m.data.err)
				jui.IconButton(c, jui.IconRefresh, "retry project memory file", "重试", false, a.retryProjectMemory)
			})
		case m.loading && m.data.text == "":
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				a.spinner(c, "project memory file", t.TextMuted)
				ui.Text(c, "正在读取文件…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
		case m.data.text == "":
			ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
				ui.Icon(c, jui.IconFile).FontSize(24).TextColor(t.TextMuted).Tooltip("空文件")
				ui.Text(c, "空文件").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
		default:
			if cards, ok := projectMemoryCards(m.data.text); ok && !m.data.truncated {
				a.projectMemoryCards(c, cards)
				return
			}
			text := m.data.text
			ui.TextArea(c, &text).ReadOnly(true).Grow(1).FillWidth().MinHeight(0).
				Font("monospace").FontSize(textSize(textCode, 0)).Label("project memory text")
		}
	})
}

// projectMemoryCards draws the index as the design's paper cards: a name, a
// sentence, and a hairline around each.
func (a *App) projectMemoryCards(c *ui.Context, cards []projectMemoryCard) {
	t := c.Theme()
	ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Label("project memory cards").Children(func() {
		ui.Column(c).FillWidth().Gap(10).Padding(10, 0).Children(func() {
			for i, card := range cards {
				ui.Column(c).FillWidth().Padding(11).Gap(4).Radius(8).
					Background(t.Background).BorderWidth(0.5).BorderColor(t.Border).
					Label("memory card " + strconv.Itoa(i)).Children(func() {
					ui.Text(c, card.title).FontSize(textSize(textInterface, 0)).FontWeight(600).
						TextColor(t.Text).SingleLine()
					if card.body != "" {
						ui.Text(c, card.body).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
					}
				})
			}
		})
	})
}
