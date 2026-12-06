package app

import (
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// settingsSection is the one settings page shown in the content frame.
type settingsSection uint8

const (
	settingsSectionAppearance settingsSection = iota
	settingsSectionNotifications
	settingsSectionProjects
	settingsSectionPaths
	settingsSectionConnections
	settingsSectionAbout
)

var settingsSections = [...]settingsSection{
	settingsSectionAppearance,
	settingsSectionNotifications,
	settingsSectionProjects,
	settingsSectionPaths,
	settingsSectionConnections,
	settingsSectionAbout,
}

func (s settingsSection) title() string {
	switch s {
	case settingsSectionAppearance:
		return "外观"
	case settingsSectionNotifications:
		return "通知"
	case settingsSectionProjects:
		return "项目"
	case settingsSectionPaths:
		return "路径"
	case settingsSectionConnections:
		return "连接"
	default:
		return "关于"
	}
}

func (s settingsSection) navLabel() string {
	switch s {
	case settingsSectionAppearance:
		return "appearance"
	case settingsSectionNotifications:
		return "notifications"
	case settingsSectionProjects:
		return "projects"
	case settingsSectionPaths:
		return "paths"
	case settingsSectionConnections:
		return "connections"
	default:
		return "about"
	}
}

func (s settingsSection) icon() *ui.SVG {
	switch s {
	case settingsSectionAppearance:
		return jui.IconMonitor
	case settingsSectionNotifications:
		return jui.IconBell
	case settingsSectionProjects:
		return jui.IconProjects
	case settingsSectionPaths:
		return jui.IconFolder
	case settingsSectionConnections:
		return jui.IconGlobe
	default:
		return jui.IconHelp
	}
}

func (s settingsSection) description() string {
	switch s {
	case settingsSectionAppearance:
		return "管理默认模型、窗口主题、字体与文字大小。"
	case settingsSectionNotifications:
		return "jijm 在后台时通知 turn 完成和 worker 状态变化。"
	case settingsSectionProjects:
		return "管理项目、所在机器与目录；新建和编辑都在这里完成。"
	case settingsSectionPaths:
		return "程序、GitHub 与仓库路径；留空会自动检测。"
	case settingsSectionConnections:
		return "移动端访问与远端 host 连接。"
	default:
		return "jijm 的版本与运行信息。"
	}
}

const (
	settingsNavWidth      float32 = 176
	settingsFormLabelBase float32 = 116
	settingsFormMaxWidth  float32 = 760
	// settingsProjectsMaxWidth lets the project rows and their forms use the
	// extra width Settings has over the old projects dialog.
	settingsProjectsMaxWidth float32 = 960
)

func (a *App) settingsFormLabelWidth(c *ui.Context) float32 {
	width, _ := c.Size()
	if float32(width)-a.sidebarWidth-1 < 520 {
		return 88
	}
	return settingsFormLabelBase
}

// settingsFrame replaces the chat/inspector area while Settings is open.
func (a *App) settingsFrame(c *ui.Context) {
	width, _ := c.Size()
	frameWidth := float32(width) - a.sidebarWidth - 1
	ui.Column(c).FillWidth().FillHeight().Label("settings frame").Children(func() {
		a.settingsFrameHeader(c)
		if frameWidth >= 640 {
			ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				a.settingsNavColumn(c)
				a.settingsFormPane(c, frameWidth)
			})
			return
		}
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			a.settingsNavRow(c)
			a.settingsFormPane(c, frameWidth)
		})
	})
}

func (a *App) settingsFrameHeader(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Label("settings header").Height(jui.BandHeight).Shrink(0).FillWidth().
		Gap(8).Padding(0, 12).AlignItems(ui.Center).Background(t.Background).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		jui.IconButton(c, jui.IconArrowLeft, "close settings", "返回", false, a.closeSettings)
		ui.Icon(c, jui.IconGear).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, "设置").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
		ui.Spacer(c)
	})
}

func (a *App) settingsNavColumn(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Width(settingsNavWidth).Shrink(0).FillHeight().Padding(8).Gap(2).
		BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Label("settings nav").Children(func() {
		for _, section := range settingsSections {
			a.settingsNavButton(c, section, false)
		}
	})
}

func (a *App) settingsNavRow(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Shrink(0).Padding(8, 12).Gap(2).Wrap().
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Label("settings nav").Children(func() {
		for _, section := range settingsSections {
			a.settingsNavButton(c, section, true)
		}
	})
}

func (a *App) settingsNavButton(c *ui.Context, section settingsSection, compact bool) {
	t := c.Theme()
	active := a.settingsForm.section == section
	b := ui.ButtonBase(c).Label("settings nav " + section.navLabel()).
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
		ui.Icon(c, section.icon()).FontSize(14).TextColor(color).Shrink(0)
		ui.Text(c, section.title()).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine()
	})
	if b.Clicked() {
		if a.settingsForm.section == settingsSectionProjects && section != settingsSectionProjects {
			a.leaveProjectSettings()
		}
		a.settingsForm.section = section
	}
}

func (a *App) settingsFormPane(c *ui.Context, frameWidth float32) {
	padding := float32(24)
	if frameWidth < 640 {
		padding = 16
	}
	maxWidth := settingsFormMaxWidth
	if a.settingsForm.section == settingsSectionProjects {
		maxWidth = settingsProjectsMaxWidth
	}
	ui.Scroll(c).FillWidth().FillHeight().Grow(1).MinHeight(0).Label("settings content").Children(func() {
		ui.Column(c).FillWidth().MaxWidth(maxWidth).
			Padding(20, padding, 28, padding).Label("settings form").Children(func() {
			a.settingsSectionView(c, a.settingsForm.section)
		})
	})
}

func (a *App) settingsSectionView(c *ui.Context, section settingsSection) {
	ui.Column(c).FillWidth().Gap(24).Children(func() {
		settingsSectionHeader(c, section.title(), section.description())
		switch section {
		case settingsSectionAppearance:
			ui.Column(c).FillWidth().Gap(24).Children(func() {
				ui.Column(c).FillWidth().Gap(16).Children(func() {
					settingsGroupHeading(c, "模型与主题")
					a.settingsChoices(c)
				})
				a.settingsFonts(c)
				a.settingsTextSizes(c)
			})
		case settingsSectionNotifications:
			a.settingsNotifications(c)
		case settingsSectionProjects:
			a.settingsProjects(c)
		case settingsSectionPaths:
			ui.Column(c).FillWidth().Gap(24).Children(func() {
				ui.Column(c).FillWidth().Gap(16).Children(func() {
					settingsGroupHeading(c, "程序位置")
					a.settingsProgramPaths(c)
				})
				ui.Column(c).FillWidth().Gap(16).Children(func() {
					settingsGroupHeading(c, "GitHub")
					a.settingsGitHubPaths(c)
				})
			})
		case settingsSectionConnections:
			ui.Column(c).FillWidth().Gap(24).Children(func() {
				ui.Column(c).FillWidth().Gap(16).Children(func() {
					settingsGroupHeading(c, "移动端")
					a.settingsMobile(c)
				})
				ui.Column(c).FillWidth().Gap(16).Children(func() {
					settingsGroupHeading(c, "远端 host")
					a.settingsRemoteHosts(c)
				})
			})
		case settingsSectionAbout:
			a.settingsAbout(c)
		}
	})
}

func settingsSectionHeader(c *ui.Context, title, description string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, title).FontSize(textSize(textInterface, 4)).FontWeight(600).TextColor(t.Text)
		ui.Text(c, description).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func settingsGroupHeading(c *ui.Context, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
		Padding(0, 0, 2, 0)
}

// settingsFormRow is the one label/control grid every settings page uses.
// The row is named after its control, after the control is built, so a
// lookup by that name reaches the control itself even when the row grows
// taller than one control, as a font row with its sample does.
func (a *App) settingsFormRow(c *ui.Context, id, label string, control func()) {
	t := c.Theme()
	row := ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).MinHeight(32).Children(func() {
		ui.Text(c, label).Label(id + " label").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Width(a.settingsFormLabelWidth(c)).Shrink(0).SingleLine()
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(control)
	})
	row.Label(id)
}

func settingsFormHelp(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, -1)).TextColor(c.Theme().TextMuted).FillWidth()
}

func (a *App) settingsAbout(c *ui.Context) {
	version := a.runningVersion()
	st := &a.updateCheck
	a.settingsFormRow(c, "settings version "+version, "版本", func() {
		ui.Text(c, version).FontSize(textSize(textInterface, 1)).TextColor(c.Theme().Text).
			SingleLine().Label("settings version " + version)
	})
	a.settingsFormRow(c, "settings update", "更新", func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			btn := actionButton(c, actionNeutral, "检查更新", "check for updates",
				"检查更新 · 当前版本 "+version, st.checking || st.installing || st.installed, func() { a.checkUpdates(st) })
			btn.BorderWidth(0.5).BorderColor(c.Theme().Border)
		})
		a.updateStatusRow(c, st, version)
	})
}
