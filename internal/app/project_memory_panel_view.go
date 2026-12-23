package app

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func projectMemoryDigest(a *App) string {
	target, hasProject := a.projectMemoryTarget()
	m := &a.projectMemory
	var b strings.Builder
	fmt.Fprintf(&b, "%t|%s|%s|%s|%t|%t|%s|%d|%d|%t|%s|%s|%t|%d|%s",
		hasProject, target.key, target.on, target.path, m.loading, m.showList, m.selected,
		len(m.data.entries), len(m.data.text), m.data.empty, m.data.file, m.data.err,
		m.data.truncated, m.data.size, m.data.dir)
	for _, entry := range m.data.entries {
		fmt.Fprintf(&b, "|%s:%d", entry.name, entry.size)
	}
	return b.String()
}

// projectMemoryPanelView is the inspector's read-only Project memory tab.
// Wide shows the file list beside the document; narrow drills from the
// list into one document with a Back control.
func (a *App) projectMemoryPanelView() {
	stateKey := sel(a, func() string { return projectMemoryDigest(a) })
	ui.Dynamic(func() {
		stateKey.Get()
		a.syncProjectMemoryPanel()
		target, hasProject := a.projectMemoryTarget()
		m := &a.projectMemory
		a.projectMemoryHeader(target, hasProject)
		jui.Hairline(s.Palette.Border, false)
		switch {
		case !hasProject:
			projectMemoryNotice(jui.IconMemory, i18n.T("Select a project", "选择一个项目"), i18n.T("Project memory follows the currently selected project", "项目记忆跟随当前选中的项目"))
			return
		case m.data.err != "" && len(m.data.entries) == 0 && !m.loading:
			a.projectMemoryError()
			return
		case m.data.empty:
			projectMemoryNotice(jui.IconMemory, i18n.T("This project has no memory yet", "这个项目还没有记忆"), i18n.T("MEMORY.md and *.md files will appear here", "MEMORY.md 和 *.md 文件会显示在这里"))
			return
		case m.loading && len(m.data.entries) == 0 && m.data.file == "":
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
				a.spinner("project memory loading", s.Palette.TextMuted)
				ui.Text(i18n.T("Reading project memory…", "正在读取项目记忆…")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
			})
			return
		}
		if a.inspectorWide() {
			a.projectMemoryWideView()
			return
		}
		a.projectMemoryNarrowView()
	})
}

// projectMemoryHeader names the page and carries the file total beside the
// refresh, the design's one 42 DIP row. The machine and directory the read
// follows ride the title's tooltip instead of a second row.
func (a *App) projectMemoryHeader(target projectMemoryTarget, hasProject bool) {
	m := &a.projectMemory

	where := i18n.T("Select a project", "选择一个项目")
	if hasProject {
		dir := m.data.dir
		if dir == "" {
			dir = target.path
		}
		where = projectMemoryHost(target) + ":" + dir
	}
	ui.Row().Label("project memory header").Description(where).Style(s.Gap(jui.Space8), s.Height(jui.InspectorHeaderHeight), s.Padding(0, jui.Space16), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		ui.Text(i18n.T("Project memory", "项目记忆")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.SingleLine(true), s.NoShrink(true)).Tooltip(where)
		ui.Text("· memory").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).Tooltip(where)
		ui.Spacer()
		if hasProject && len(m.data.entries) > 0 {
			ui.Text(strconv.Itoa(len(m.data.entries))+i18n.T(" files", " 文件")).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
				TextMuted), s.SingleLine(true), s.NoShrink(true))
		}
		if m.loading {
			a.spinner("project memory", s.Palette.TextMuted)
		}
		if m.data.truncated {
			ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.Warning)).
				Tooltip(projectMemoryTruncationTip())
		}
		reason := ""
		switch {
		case !hasProject:
			reason = i18n.T("Select a project", "选择一个项目")
		case m.loading:
			reason = i18n.T("Loading", "正在加载")
		}
		filesIconButtonReason(jui.IconRefresh, "refresh project memory", i18n.T("Refresh", "刷新"), reason,
			!hasProject || m.loading, func() {
				a.refreshProjectMemory()
				a.publishUI()
			})
	})
}

func (a *App) projectMemoryError() {
	text := a.projectMemory.data.err
	ui.Row().Style(s.Gap(jui.Space8), s.Padding(jui.Space8, jui.Space12), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Grow(1), s.MinWidth(0)).Tooltip(text)
		jui.IconButton(jui.IconRefresh, "retry project memory", i18n.T("Retry", "重试"), false, func() {
			a.retryProjectMemory()
			a.publishUI()
		})
	})
}

func projectMemoryNotice(ic *ui.SVG, title, detail string) {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8), s.Padding(0, jui.Space24)).Children(func() {
		ui.Icon(ic).Style(s.FontSize(26), s.TextColor(s.Palette.TextMuted))
		ui.Text(title).Style(s.FontSize(textSize(textInterface, 1)), s.TextColor(s.Palette.Text))
		ui.Text(detail).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
	})
}

func (a *App) projectMemoryWideView() {
	width := a.inspectorWidth()
	// The design keeps the file index a fixed 190 of the 516 DIP panel.
	list := min(float32(190), width*.38)
	ui.Row().Style(s.Gap(0), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.ScrollView().Style(s.Width(list), s.AlignSelf(s.Stretch)).Children(func() { a.projectMemoryList() })
		jui.Hairline(s.Palette.Border, true)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.AlignSelf(s.Stretch)).
			Children(func() { a.projectMemoryDocument() })
	})
}

func (a *App) projectMemoryNarrowView() {
	m := &a.projectMemory
	if m.showList || len(m.data.entries) == 0 {
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).
			Children(func() { a.projectMemoryList() })
		return
	}
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(jui.SpaceTight, jui.Space8)).Children(func() {
		ui.Row().Style(s.Padding(0, 0, jui.SpaceTight, 0), s.NoShrink(true)).Children(func() {
			jui.IconButton(jui.IconArrowLeft, "memory back", i18n.T("Back to list", "返回列表"), false, func() {
				m.showList = true
				a.publishUI()
			})
		})
		a.projectMemoryDocument()
	})
}

func projectMemoryEmptyLine(text string) {
	ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space4, jui.Space8))
}

// projectMemoryList draws the pages of the index directory: name and size,
// the index first. A row chooses the document.
func (a *App) projectMemoryList() {
	m := &a.projectMemory

	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight), s.Padding(jui.Space12, jui.Space12)).Children(func() {
		if len(m.data.entries) == 0 {
			projectMemoryEmptyLine(i18n.T("No memory files yet", "还没有记忆文件"))
		}
		for _, entry := range m.data.entries {
			entry := entry
			name := entry.name
			selected := m.selected == name
			height := float32(24)
			if selected {
				height = 26
			}
			row := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(height), s.Padding(0, jui.Space8), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.Surface)), s.When(selected, s.Background(s.Palette.SurfaceHover))).
				Label("memory file " + name).Tooltip(name)
			row.Children(func() {
				ui.Text(name).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.
					Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				if selected {
					ui.Text(formatBytes(int(entry.size))).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.
						TextMuted), s.NoShrink(true))
				}
			})
			row.OnClick(func() {
				a.openProjectMemoryFile(name)
				a.publishUI()
			})
		}
	})
}

// projectMemoryDocument is the read-only body: the file's name and size,
// then its text as sent. No Markdown is rendered; line breaks and the
// truncation note stay visible.
func (a *App) projectMemoryDocument() {
	m := &a.projectMemory

	name := m.data.file
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Padding(jui.Space16, jui.Space16, 0, jui.Space16)).Label("project memory document").
		Children(func() {
			ui.Row().Style(s.Height(26), s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(name)
				if m.loading {
					a.spinner("project memory file", s.Palette.TextMuted)
				}
				if m.data.truncated {
					ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.Warning)).
						Tooltip(projectMemoryTruncationTip())
				}
				if m.data.size > 0 {
					ui.Text(formatBytes(int(m.data.size))).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
						TextMuted), s.NoShrink(true))
				}
			})
			switch {
			case m.data.err != "":
				ui.Row().Style(s.Gap(jui.Space8), s.Padding(jui.Space8, jui.SpaceTight), s.Align(s.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger), s.NoShrink(true))
					ui.Text(m.data.err).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Grow(1), s.MinWidth(0)).Tooltip(m.data.err)
					jui.IconButton(jui.IconRefresh, "retry project memory file", i18n.T("Retry", "重试"), false, func() {
						a.retryProjectMemory()
						a.publishUI()
					})
				})
			case m.loading && m.data.text == "":
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
					a.spinner("project memory file", s.Palette.TextMuted)
					ui.Text(i18n.T("Reading file…", "正在读取文件…")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				})
			case m.data.text == "":
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
					ui.Icon(jui.IconFile).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Tooltip(i18n.T("Empty file", "空文件"))
					ui.Text(i18n.T("Empty file", "空文件")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				})
			default:
				if cards, ok := projectMemoryCards(m.data.text); ok && !m.data.truncated {
					a.projectMemoryCards(cards)
					return
				}
				ui.TextArea(a.bindString(&m.data.text)).ReadOnly(true).Label("project memory text").
					Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Font("monospace"), s.FontSize(textSize(textCode, 0)))
			}
		})
}

// projectMemoryCards draws the index as the design's paper cards: a name, a
// sentence, and a hairline around each.
func (a *App) projectMemoryCards(cards []projectMemoryCard) {
	ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Label("project memory cards").Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Padding(jui.Space12, 0)).Children(func() {
			for i, card := range cards {
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12), s.Gap(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.
					Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.
					Border)).
					Label("memory card " + strconv.Itoa(i)).Children(func() {
					ui.Text(card.title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.
						Text), s.SingleLine(true))
					if card.body != "" {
						ui.Text(card.body).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
					}
				})
			}
		})
	})
}
