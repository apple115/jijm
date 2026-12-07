package settings

import (
	"github.com/egoist/mygo/style"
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

func Render(m Model, dispatch func(Command)) {
	size := ui.Current().Size()
	frameWidth := func() float32 { return float32(size.Get().Width) - m.SidebarWidth - 1 }
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Label("settings frame").Children(func() {
		frameHeader(m, dispatch)
		ui.Show(func() bool { return frameWidth() >= 640 }, func() {
			ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				navColumn(m, dispatch)
				formPane(m, dispatch)
			})
		}, func() {
			ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				navRow(m, dispatch)
				formPane(m, dispatch)
			})
		})
	})
}

func frameHeader(m Model, dispatch func(Command)) {
	ui.Row().Label("settings header").Style(style.Height(jui.BandHeight), style.NoShrink(true), style.Width(style.Fill), style.Gap(8), style.Padding(0, 12), style.Align(style.Center), style.Background(style.Palette.
		Background), style.BorderColor(style.Palette.
		Border), style.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		jui.IconButton(jui.IconArrowLeft, "close settings", "返回", false, func() {
			dispatch(Close{})
		})
		ui.Icon(jui.IconGear).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
		ui.Text("设置").Style(style.FontSize(m.textSize(TextInterface, 1)), style.FontWeight(600), style.TextColor(style.Palette.Text))
		ui.Spacer()
	})
}

func navColumn(m Model, dispatch func(Command)) {
	ui.Column().Style(style.Width(navWidth), style.NoShrink(true), style.Height(style.Fill), style.Padding(8), style.Gap(2), style.BorderColor(style.Palette.
		Border), style.BorderWidth(0, 0.5, 0, 0)).Label("settings nav").Children(func() {
		for _, section := range sectionList {
			navButton(m, section, false, dispatch)
		}
	})
}

func navRow(m Model, dispatch func(Command)) {
	ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(8, 12), style.Gap(2), style.Wrap(true), style.BorderColor(style.Palette.
		Border), style.BorderWidth(0, 0, 0.5, 0)).Label("settings nav").Children(func() {
		for _, section := range sectionList {
			navButton(m, section, true, dispatch)
		}
	})
}

func navButton(m Model, section Section, compact bool, dispatch func(Command)) {
	active := m.Section == section
	attrs := []style.Attr{style.Justify(style.Start), style.Gap(7), style.Radius(6)}
	if compact {
		attrs = append(attrs, style.Height(30), style.Padding(0, 8))
	} else {
		attrs = append(attrs, style.Width(style.Fill), style.Height(34), style.Padding(0, 10))
	}
	color := style.Palette.TextMuted
	if active {
		color = style.Palette.Text
		attrs = append(attrs, style.Background(style.Palette.Surface))
	} else {
		attrs = append(attrs, style.Hover(style.Background(style.Palette.SurfaceHover)))
	}
	b := ui.ButtonBase().Label("settings nav " + section.NavLabel()).Style(attrs...)
	b.Children(func() {
		ui.Icon(section.Icon()).Style(style.FontSize(14), style.TextColor(color), style.NoShrink(true))
		ui.Text(section.Title()).Style(style.FontSize(m.textSize(TextInterface, 0)), style.TextColor(color), style.SingleLine(true))
	})
	b.OnClick(func() {
		dispatch(SelectSection{Section: section})
	})
}

func formPane(m Model, dispatch func(Command)) {
	size := ui.Current().Size()
	maxWidth := formMaxWidth
	if m.Section == SectionProjects {
		maxWidth = projectsWidth
	}
	ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.MinHeight(0)).Label("settings content").Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(maxWidth), style.Padding(func() style.Edges {
			padding := float32(24)
			if float32(size.Get().Width)-m.SidebarWidth-1 < 640 {
				padding = 16
			}
			return style.Pad(20, padding, 28, padding)
		})).Label("settings form").Children(func() {
			sectionView(m, dispatch)
		})
	})
}

func sectionView(m Model, dispatch func(Command)) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(24)).Children(func() {
		sectionHeader(m, m.Section.Title(), m.Section.Description())
		switch m.Section {
		case SectionAppearance:
			appearanceSection(m, dispatch)
		case SectionPaths:
			pathsSection(m, dispatch)
		case SectionConnections:
			connectionsSection(m, dispatch)
		default:
			if m.Body != nil {
				m.Body()
			}
		}
	})
}

func sectionHeader(m Model, title, description string) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Text(title).Style(style.FontSize(m.textSize(TextInterface, 4)), style.FontWeight(600), style.TextColor(style.Palette.Text))
		ui.Text(description).Style(style.FontSize(m.textSize(TextInterface, 0)), style.TextColor(style.Palette.TextMuted))
	})
}

func groupHeading(m Model, text string) {
	ui.Text(text).Style(style.FontSize(m.textSize(TextInterface, 1)), style.FontWeight(600), style.TextColor(style.Palette.Text), style.Padding(0, 0, 2, 0))
}

func formLabelWidth(m Model) func() float32 {
	size := ui.Current().Size()
	return func() float32 {
		if float32(size.Get().Width)-m.SidebarWidth-1 < 520 {
			return 88
		}
		return formLabelBase
	}
}

func formRow(m Model, id, label string, control func()) {
	row := ui.Row().Style(style.Width(style.Fill), style.Gap(16), style.Align(style.Center), style.MinHeight(32)).Children(func() {
		ui.Text(label).Label(id+" label").Style(style.FontSize(m.textSize(TextInterface, 0)), style.TextColor(style.Palette.
			TextMuted), style.Width(formLabelWidth(m)), style.NoShrink(true), style.SingleLine(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(control)
	})
	row.Label(id)
}

func formHelp(m Model, text string) {
	ui.Text(text).Style(style.FontSize(m.textSize(TextInterface, -1)), style.TextColor(style.Palette.TextMuted), style.Width(style.Fill))
}

func ActionInk(t *ui.Theme, hovered bool) style.Color {
	if hovered {
		return t.Text
	}
	return t.TextMuted.Mix(t.Text, 0.55)
}

func iconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	attrs := []style.Attr{
		style.Padding(5),
		style.Radius(6),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
	}
	if disabled {
		attrs = append(attrs, ui.LiveOpacity(0.35))
	}
	b := ui.ButtonBase().Style(attrs...).Label(label).Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Icon(ic).Style(style.FontSize(13), style.TextColor(ActionInk(t, false)))
	})
	b.OnClick(func() {
		fn()
	})
	return b
}

type actionKind int

const (
	actionNeutral actionKind = iota
	actionPrimary
	actionDanger
)

func actionButton(m Model, kind actionKind, text, label, tip string, disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	attrs := []style.Attr{style.Padding(5, 12), style.Radius(6)}
	switch kind {
	case actionPrimary:
		attrs = append(attrs, style.TextColor(style.Palette.AccentText), style.Background(style.Palette.Accent))
		if disabled {
			attrs = append(attrs, ui.LiveOpacity(0.4))
		} else {
			attrs = append(attrs, style.Hover(style.Background(style.Palette.AccentHover)))
		}
	case actionDanger:
		attrs = append(attrs, style.TextColor(style.Hex("#ffffff")), style.Background(style.Palette.Danger))
		if disabled {
			attrs = append(attrs, ui.LiveOpacity(0.4))
		} else {
			attrs = append(attrs, style.Hover(style.Background(t.Danger.Mix(t.Text, 0.15))))
		}
	}
	b := ui.ButtonBase().Style(attrs...).Label(label).Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Text(text).Style(style.FontSize(m.textSize(TextInterface, 1)), style.SingleLine(true))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}

func destructiveFooter(m Model, cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	c := ui.Current()
	if reason != "" {
		ui.Text(reason).Style(style.FontSize(m.textSize(TextInterface, 0)), style.TextColor(style.Palette.Danger), style.Width(style.Fill))
	}
	t := c.Theme()
	ui.Row().Style(style.Width(style.Fill), style.Height(52), style.MinHeight(0), style.Align(style.Center), style.BorderColor(style.Palette.
		Border), style.BorderWidth(0.5, 0, 0, 0)).Children(func() {
		ui.Text("esc 关闭").Style(style.FontSize(m.textSize(TextInterface, -1)), style.TextColor(jui.InkTertiaryColor(t)), style.SingleLine(true))
		ui.Spacer()
		ui.Row().Style(style.Gap(6), style.Justify(style.End)).Children(func() {
			actionButton(m, actionNeutral, "取消", cancelLabel, "取消并关闭", false, cancel).AutoFocus()
			actionButton(m, actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
		})
	})
}
