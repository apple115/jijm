package settings

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func pageTextPrimary() func() style.Color {
	return func() style.Color { return jui.SettingsTextPrimary(ui.Current().Theme()) }
}

func pageTextSecondary() func() style.Color {
	return func() style.Color { return jui.SettingsTextSecondary(ui.Current().Theme()) }
}

func pageSurface() func() style.Color {
	return func() style.Color { return jui.SettingsSurface(ui.Current().Theme()) }
}

func pageIconBox[C style.ColorValue](ic *ui.SVG, color C) ui.Element {
	return ui.Box().Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
		ui.Icon(ic).Style(style.FontSize(18), style.TextColor(color))
	})
}

func revealActions(build func()) {
	ui.Row().Style(style.Gap(jui.Space4), style.NoShrink(true),
		style.Opacity(0),
		style.GroupHover(style.Opacity(1)),
		style.GroupFocusWithin(style.Opacity(1)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true})).
		Children(build)
}

func (s Section) Title() string {
	switch s {
	case SectionAppearance:
		return i18n.T("Appearance", "外观")
	case SectionNotifications:
		return i18n.T("Notifications", "通知")
	case SectionProjects:
		return i18n.T("Projects", "项目")
	case SectionPaths:
		return i18n.T("Paths", "路径")
	case SectionConnections:
		return i18n.T("Connections", "连接")
	default:
		return i18n.T("About", "关于")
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
		return i18n.T("Model, theme, fonts.", "模型、主题、字体")
	case SectionNotifications:
		return i18n.T("Background alerts.", "后台提醒")
	case SectionProjects:
		return i18n.T("Projects & directories.", "项目与目录")
	case SectionPaths:
		return i18n.T("Empty = auto-detect.", "留空自动检测")
	case SectionConnections:
		return i18n.T("Mobile & hosts.", "移动与主机")
	default:
		return i18n.T("Version & runtime.", "版本与运行")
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
	ui.Row().Label("settings header").Style(style.Height(48), style.NoShrink(true), style.Width(style.Fill), style.Gap(jui.Space12), style.Padding(0, jui.Space16), style.Align(style.Center), style.Background(style.Palette.Background)).Children(func() {
		jui.IconButton(jui.IconArrowLeft, "close settings", i18n.T("Back", "返回"), false, func() {
			dispatch(Close{})
		})
		pageIconBox(jui.IconGear, pageTextSecondary())
		ui.Text(i18n.T("Settings", "设置")).Style(style.FontSize(18), style.FontWeight(700), style.TextColor(pageTextPrimary()))
		ui.Spacer()
	})
}

func navColumn(m Model, dispatch func(Command)) {
	ui.Column().Style(style.Width(navWidth), style.NoShrink(true), style.Height(style.Fill), style.Padding(jui.Space16), style.Gap(jui.Space4)).Label("settings nav").Children(func() {
		for _, section := range sectionList {
			navButton(m, section, false, dispatch)
		}
	})
}

func navRow(m Model, dispatch func(Command)) {
	ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(jui.Space12, jui.Space16), style.Gap(jui.Space4), style.Wrap(true)).Label("settings nav").Children(func() {
		for _, section := range sectionList {
			navButton(m, section, true, dispatch)
		}
	})
}

func navButton(m Model, section Section, compact bool, dispatch func(Command)) {
	active := m.Section == section
	attrs := []style.Attr{style.Justify(style.Start), style.Gap(jui.Space8), style.Radius(jui.RadiusSM)}
	if compact {
		attrs = append(attrs, style.Height(36), style.Padding(0, jui.Space12))
	} else {
		attrs = append(attrs, style.Width(style.Fill), style.Height(36), style.Padding(0, jui.Space12))
	}
	color := pageTextSecondary()
	weight := style.Weight(400)
	if active {
		color = pageTextPrimary()
		weight = 600
		attrs = append(attrs, style.Background(pageSurface()))
	} else {
		attrs = append(attrs, style.Hover(style.Background(style.Palette.SurfaceHover)))
	}
	b := ui.ButtonBase().Label("settings nav " + section.NavLabel()).Style(attrs...)
	b.Children(func() {
		pageIconBox(section.Icon(), color)
		ui.Text(section.Title()).Style(style.FontSize(14), style.FontWeight(weight), style.TextColor(color), style.SingleLine(true))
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
			padding := float32(36)
			if float32(size.Get().Width)-m.SidebarWidth-1 < 640 {
				padding = 24
			}
			return style.Pad(36, padding, 48, padding)
		})).Label("settings form").Children(func() {
			sectionView(m, dispatch)
		})
	})
}

func sectionView(m Model, dispatch func(Command)) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space32)).Children(func() {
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

func sectionHeader(_ Model, title, _ string) {
	ui.Text(title).Style(style.FontSize(18), style.FontWeight(700), style.TextColor(pageTextPrimary()))
}

func groupHeading(_ Model, text string) {
	ui.Text(text).Style(style.FontSize(16), style.FontWeight(600), style.TextColor(pageTextPrimary()))
}

func formLabelWidth(m Model) func() float32 {
	size := ui.Current().Size()
	return func() float32 {
		if float32(size.Get().Width)-m.SidebarWidth-1 < 520 {
			return 96
		}
		return 128
	}
}

func formRow(m Model, id, label string, control func()) {
	row := ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space24), style.Align(style.Center), style.MinHeight(52), style.Padding(jui.Space12, 0)).Group().Children(func() {
		ui.Text(label).Label(id+" label").Style(style.FontSize(14), style.FontWeight(500), style.TextColor(pageTextPrimary()), style.Width(formLabelWidth(m)), style.NoShrink(true), style.SingleLine(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(jui.Space8)).Children(control)
	})
	row.Label(id)
}

func formHelp(_ Model, text string) {
	ui.Text(text).Style(style.FontSize(14), style.TextColor(pageTextSecondary()), style.Width(style.Fill))
}

func destructiveFooter(m Model, cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(reason).Style(style.FontSize(14), style.TextColor(style.Palette.Danger), style.Width(style.Fill))
	}
	ui.Row().Style(style.Width(style.Fill), style.Height(48), style.MinHeight(0), style.Align(style.Center)).Children(func() {
		ui.Spacer()
		ui.Row().Style(style.Gap(jui.Space8), style.Justify(style.End)).Children(func() {
			jui.Button(jui.ButtonSecondary, i18n.T("Cancel", "取消"), cancelLabel, "", false, cancel).AutoFocus()
			jui.Button(jui.ButtonDanger, actionText, actionLabel, actionTip, disabled, confirm)
		})
	})
}
