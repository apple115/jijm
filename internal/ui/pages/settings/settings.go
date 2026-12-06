package settings

import (
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func (s Section) Title() string {
	switch s {
	case SectionAppearance:
		return "外观"
	case SectionNotifications:
		return "通知"
	case SectionProjects:
		return "项目"
	case SectionPaths:
		return "路径"
	case SectionConnections:
		return "连接"
	default:
		return "关于"
	}
}

func (s Section) NavLabel() string {
	switch s {
	case SectionAppearance:
		return "appearance"
	case SectionNotifications:
		return "notifications"
	case SectionProjects:
		return "projects"
	case SectionPaths:
		return "paths"
	case SectionConnections:
		return "connections"
	default:
		return "about"
	}
}

func (s Section) Icon() *ui.SVG {
	switch s {
	case SectionAppearance:
		return jui.IconMonitor
	case SectionNotifications:
		return jui.IconBell
	case SectionProjects:
		return jui.IconProjects
	case SectionPaths:
		return jui.IconFolder
	case SectionConnections:
		return jui.IconGlobe
	default:
		return jui.IconHelp
	}
}

func (s Section) Description() string {
	switch s {
	case SectionAppearance:
		return "管理默认模型、窗口主题、字体与文字大小。"
	case SectionNotifications:
		return "jijm 在后台时通知 turn 完成和 worker 状态变化。"
	case SectionProjects:
		return "管理项目、所在机器与目录；新建和编辑都在这里完成。"
	case SectionPaths:
		return "程序、GitHub 与仓库路径；留空会自动检测。"
	case SectionConnections:
		return "移动端访问与远端 host 连接。"
	default:
		return "jijm 的版本与运行信息。"
	}
}

const (
	navWidth      float32 = 176
	formLabelBase float32 = 116
	formMaxWidth  float32 = 760
	projectsWidth float32 = 960
)

func Render(c *ui.Context, m Model, dispatch func(Command)) {
	width, _ := c.Size()
	frameWidth := float32(width) - m.SidebarWidth - 1
	ui.Column(c).FillWidth().FillHeight().Label("settings frame").Children(func() {
		frameHeader(c, m, dispatch)
		if frameWidth >= 640 {
			ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				navColumn(c, m, dispatch)
				formPane(c, m, frameWidth, dispatch)
			})
			return
		}
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			navRow(c, m, dispatch)
			formPane(c, m, frameWidth, dispatch)
		})
	})
}

func frameHeader(c *ui.Context, m Model, dispatch func(Command)) {
	t := c.Theme()
	ui.Row(c).Label("settings header").Height(jui.BandHeight).Shrink(0).FillWidth().
		Gap(8).Padding(0, 12).AlignItems(ui.Center).Background(t.Background).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		jui.IconButton(c, jui.IconArrowLeft, "close settings", "返回", false, func() {
			dispatch(Close{})
		})
		ui.Icon(c, jui.IconGear).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, "设置").FontSize(m.textSize(TextInterface, 1)).FontWeight(600).TextColor(t.Text)
		ui.Spacer(c)
	})
}

func navColumn(c *ui.Context, m Model, dispatch func(Command)) {
	t := c.Theme()
	ui.Column(c).Width(navWidth).Shrink(0).FillHeight().Padding(8).Gap(2).
		BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Label("settings nav").Children(func() {
		for _, section := range sectionList {
			navButton(c, m, section, false, dispatch)
		}
	})
}

func navRow(c *ui.Context, m Model, dispatch func(Command)) {
	t := c.Theme()
	ui.Row(c).FillWidth().Shrink(0).Padding(8, 12).Gap(2).Wrap().
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("settings nav").Children(func() {
		for _, section := range sectionList {
			navButton(c, m, section, true, dispatch)
		}
	})
}

func navButton(c *ui.Context, m Model, section Section, compact bool, dispatch func(Command)) {
	t := c.Theme()
	active := m.Section == section
	b := ui.ButtonBase(c).Label("settings nav " + section.NavLabel()).
		Justify(ui.Start).Gap(7).Radius(6)
	if compact {
		b.Height(30).Padding(0, 8)
	} else {
		b.FillWidth().Height(34).Padding(0, 10)
	}
	color := t.TextMuted
	if active {
		color = t.Text
		b.Background(t.Surface)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	b.Children(func() {
		ui.Icon(c, section.Icon()).FontSize(14).TextColor(color).Shrink(0)
		ui.Text(c, section.Title()).FontSize(m.textSize(TextInterface, 0)).TextColor(color).SingleLine()
	})
	if b.Clicked() {
		dispatch(SelectSection{Section: section})
	}
}

func formPane(c *ui.Context, m Model, frameWidth float32, dispatch func(Command)) {
	padding := float32(24)
	if frameWidth < 640 {
		padding = 16
	}
	maxWidth := formMaxWidth
	if m.Section == SectionProjects {
		maxWidth = projectsWidth
	}
	ui.Scroll(c).FillWidth().FillHeight().Grow(1).MinHeight(0).Label("settings content").Children(func() {
		ui.Column(c).FillWidth().MaxWidth(maxWidth).
			Padding(20, padding, 28, padding).Label("settings form").Children(func() {
			sectionView(c, m, dispatch)
		})
	})
}

func sectionView(c *ui.Context, m Model, dispatch func(Command)) {
	ui.Column(c).FillWidth().Gap(24).Children(func() {
		sectionHeader(c, m, m.Section.Title(), m.Section.Description())
		switch m.Section {
		case SectionAppearance:
			appearanceSection(c, m, dispatch)
		case SectionPaths:
			pathsSection(c, m, dispatch)
		case SectionConnections:
			connectionsSection(c, m, dispatch)
		default:
			if m.Body != nil {
				m.Body(c)
			}
		}
	})
}

func sectionHeader(c *ui.Context, m Model, title, description string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, title).FontSize(m.textSize(TextInterface, 4)).FontWeight(600).TextColor(t.Text)
		ui.Text(c, description).FontSize(m.textSize(TextInterface, 0)).TextColor(t.TextMuted)
	})
}

func groupHeading(c *ui.Context, m Model, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(m.textSize(TextInterface, 1)).FontWeight(600).TextColor(t.Text).
		Padding(0, 0, 2, 0)
}

func formLabelWidth(c *ui.Context, m Model) float32 {
	width, _ := c.Size()
	if float32(width)-m.SidebarWidth-1 < 520 {
		return 88
	}
	return formLabelBase
}

func formRow(c *ui.Context, m Model, id, label string, control func()) {
	t := c.Theme()
	row := ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).MinHeight(32).Children(func() {
		ui.Text(c, label).Label(id + " label").FontSize(m.textSize(TextInterface, 0)).
			TextColor(t.TextMuted).Width(formLabelWidth(c, m)).Shrink(0).SingleLine()
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(control)
	})
	row.Label(id)
}

func formHelp(c *ui.Context, m Model, text string) {
	ui.Text(c, text).FontSize(m.textSize(TextInterface, -1)).TextColor(c.Theme().TextMuted).FillWidth()
}

func ActionInk(t *ui.Theme, hovered bool) ui.Color {
	if hovered {
		return t.Text
	}
	return t.TextMuted.Mix(t.Text, 0.55)
}

func iconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).Disabled(disabled)
	ink := ActionInk(t, b.Hovered())
	b.Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(ink)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
	return b
}

type actionKind int

const (
	actionNeutral actionKind = iota
	actionPrimary
	actionDanger
)

func actionButton(c *ui.Context, m Model, kind actionKind, text, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5, 12).Radius(6).Label(label).Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Text(c, text).FontSize(m.textSize(TextInterface, 1)).SingleLine()
	})
	switch kind {
	case actionPrimary:
		b.TextColor(t.AccentText).Background(t.Accent)
		if disabled {
			b.Opacity(0.4)
		} else if b.Hovered() {
			b.Background(t.AccentHover)
		}
	case actionDanger:
		b.TextColor(ui.Hex("#ffffff")).Background(t.Danger)
		if disabled {
			b.Opacity(0.4)
		} else if b.Hovered() {
			b.Background(t.Danger.Mix(t.Text, 0.15))
		}
	}
	if b.Clicked() && !disabled {
		fn()
	}
	return b
}

func destructiveFooter(c *ui.Context, m Model, cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(c, reason).FontSize(m.textSize(TextInterface, 0)).TextColor(c.Theme().Danger).FillWidth()
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Height(52).MinHeight(0).AlignItems(ui.Center).
		BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Text(c, "esc 关闭").FontSize(m.textSize(TextInterface, -1)).
			TextColor(jui.InkTertiaryColor(t)).SingleLine()
		ui.Spacer(c)
		ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
			actionButton(c, m, actionNeutral, "取消", cancelLabel, "取消并关闭", false, cancel).AutoFocus()
			actionButton(c, m, actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
		})
	})
}
