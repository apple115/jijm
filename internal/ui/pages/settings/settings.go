package settings

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func pageTextPrimary(t *ui.Theme) style.Color {
	return jui.SettingsTextPrimary(t)
}

func pageTextSecondary(t *ui.Theme) style.Color {
	return jui.SettingsTextSecondary(t)
}

func pageSurface(t *ui.Theme) style.Color {
	return jui.SettingsSurface(t)
}

func pageSurfaceHover(t *ui.Theme) style.Color {
	return jui.SettingsSurfaceHover(t)
}

func pageAccent(t *ui.Theme) style.Color {
	return jui.SettingsAccent(t)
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
	t := ui.Current().Theme()
	ui.Row().Label("settings header").Style(style.Height(48), style.NoShrink(true), style.Width(style.Fill), style.Gap(jui.Space12), style.Padding(0, jui.Space16), style.Align(style.Center), style.Background(style.Palette.Background)).Children(func() {
		iconButton(jui.IconArrowLeft, "close settings", "返回", false, func() {
			dispatch(Close{})
		})
		pageIconBox(jui.IconGear, pageTextSecondary(t))
		ui.Text("设置").Style(style.FontSize(18), style.FontWeight(700), style.TextColor(pageTextPrimary(t)))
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
	t := ui.Current().Theme()
	active := m.Section == section
	attrs := []style.Attr{style.Justify(style.Start), style.Gap(jui.Space8), style.Radius(jui.RadiusSM)}
	if compact {
		attrs = append(attrs, style.Height(36), style.Padding(0, jui.Space12))
	} else {
		attrs = append(attrs, style.Width(style.Fill), style.Height(36), style.Padding(0, jui.Space12))
	}
	color := pageTextSecondary(t)
	weight := style.Weight(400)
	if active {
		color = pageTextPrimary(t)
		weight = 600
		attrs = append(attrs, style.Background(pageSurface(t)))
	} else {
		attrs = append(attrs, style.Hover(style.Background(pageSurfaceHover(t))))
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
	t := ui.Current().Theme()
	ui.Text(title).Style(style.FontSize(18), style.FontWeight(700), style.TextColor(pageTextPrimary(t)))
}

func groupHeading(_ Model, text string) {
	t := ui.Current().Theme()
	ui.Text(text).Style(style.FontSize(16), style.FontWeight(600), style.TextColor(pageTextPrimary(t)))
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
	t := ui.Current().Theme()
	row := ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space24), style.Align(style.Center), style.MinHeight(52), style.Padding(jui.Space12, 0)).Group().Children(func() {
		ui.Text(label).Label(id+" label").Style(style.FontSize(14), style.FontWeight(500), style.TextColor(pageTextPrimary(t)), style.Width(formLabelWidth(m)), style.NoShrink(true), style.SingleLine(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(jui.Space8)).Children(control)
	})
	row.Label(id)
}

func formHelp(_ Model, text string) {
	t := ui.Current().Theme()
	ui.Text(text).Style(style.FontSize(14), style.TextColor(pageTextSecondary(t)), style.Width(style.Fill))
}

func iconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	attrs := []style.Attr{
		style.Padding(jui.Space4),
		style.Radius(jui.RadiusSM),
		style.Hover(style.Background(pageSurfaceHover(t))),
	}
	if disabled {
		attrs = append(attrs, ui.LiveOpacity(0.35))
	}
	b := ui.ButtonBase().Style(attrs...).Label(label).Disabled(disabled)
	if tip != "" {
		b.Tooltip(tip)
	}
	b.Children(func() {
		pageIconBox(ic, jui.ActionInk(t, false))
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

func actionButton(_ Model, kind actionKind, text, label, tip string, disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	attrs := []style.Attr{style.Height(36), style.Padding(0, jui.Space16), style.Radius(jui.RadiusSM)}
	textColor := pageTextPrimary(t)
	switch kind {
	case actionPrimary:
		textColor = style.Hex("#FFFFFF")
		attrs = append(attrs, style.Background(pageAccent(t)))
		if disabled {
			attrs = append(attrs, ui.LiveOpacity(0.4))
		}
	case actionDanger:
		textColor = style.Hex("#FFFFFF")
		attrs = append(attrs, style.Background(style.Palette.Danger))
		if disabled {
			attrs = append(attrs, ui.LiveOpacity(0.4))
		} else {
			attrs = append(attrs, style.Hover(style.Background(t.Danger.Mix(t.Text, 0.15))))
		}
	default:
		attrs = append(attrs, style.Background(pageSurface(t)), style.Hover(style.Background(pageSurfaceHover(t))))
	}
	b := ui.ButtonBase().Style(attrs...).Label(label).Disabled(disabled)
	if tip != "" {
		b.Tooltip(tip)
	}
	b.Children(func() {
		ui.Text(text).Style(style.FontSize(14), style.FontWeight(500), style.TextColor(textColor), style.SingleLine(true))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}

func destructiveFooter(m Model, cancelLabel, actionText, actionLabel, actionTip, reason string, disabled bool, cancel, confirm func()) {
	if reason != "" {
		ui.Text(reason).Style(style.FontSize(14), style.TextColor(style.Palette.Danger), style.Width(style.Fill))
	}
	ui.Row().Style(style.Width(style.Fill), style.Height(48), style.MinHeight(0), style.Align(style.Center)).Children(func() {
		ui.Spacer()
		ui.Row().Style(style.Gap(jui.Space8), style.Justify(style.End)).Children(func() {
			actionButton(m, actionNeutral, "取消", cancelLabel, "", false, cancel).AutoFocus()
			actionButton(m, actionDanger, actionText, actionLabel, actionTip, disabled, confirm)
		})
	})
}
