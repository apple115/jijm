package app

import (
	"github.com/egoist/mygo/ui"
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
		return "Appearance"
	case settingsSectionNotifications:
		return "Notifications"
	case settingsSectionProjects:
		return "Projects"
	case settingsSectionPaths:
		return "Paths"
	case settingsSectionConnections:
		return "Connections"
	default:
		return "About"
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
		return iconSun
	case settingsSectionNotifications:
		return iconBell
	case settingsSectionProjects:
		return iconFolder
	case settingsSectionPaths:
		return iconRoute
	case settingsSectionConnections:
		return iconPlug
	default:
		return iconInfo
	}
}

func (s settingsSection) description() string {
	switch s {
	case settingsSectionAppearance:
		return "Manage the default model, window theme, fonts and text size."
	case settingsSectionNotifications:
		return "System notifications and phone push. Automatic alerts only fire while jijm is in the background."
	case settingsSectionProjects:
		return "Manage projects, their machines and directories."
	case settingsSectionPaths:
		return "Program, GitHub and repository paths; leave blank to auto-detect."
	case settingsSectionConnections:
		return "Mobile access and remote host connections."
	default:
		return "jijm's version and runtime information."
	}
}

func (s settingsSection) group() string {
	switch s {
	case settingsSectionAppearance, settingsSectionNotifications:
		return "Personal"
	case settingsSectionProjects, settingsSectionPaths:
		return "Workspace"
	case settingsSectionConnections:
		return "Devices"
	default:
		return ""
	}
}

const (
	settingsNavWidth      float32 = 176
	settingsFormLabelBase float32 = 116
	settingsContentWidth  float32 = 720
	// settingsFormMaxWidth keeps the archive page's geometry beside the
	// settings column.
	settingsFormMaxWidth float32 = 760
	// settingsProjectsMaxWidth lets the project rows and their forms use the
	// extra width Settings has over the old projects dialog.
	settingsProjectsMaxWidth float32 = 960
)

func settingsSectionHeader(c *ui.Context, title, description string) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, title).FontSize(16).FontWeight(600).TextColor(t.Text)
		ui.Text(c, description).FontSize(12).TextColor(t.TextMuted)
	})
}

func (a *App) settingsFormLabelWidth(c *ui.Context) float32 {
	width, _ := c.Size()
	if float32(width)-a.sidebarWidth-1 < 520 {
		return 88
	}
	return settingsFormLabelBase
}

// settingsRail is the workbench rail while Settings is the active tab: the
// same 224 DIP column, turned into settings navigation.
func (a *App) settingsRail(c *ui.Context, base *ui.Theme) {
	ui.Themed(c, workbenchRailAppearance(base)).Label("settings rail").
		Width(workbenchRailWidth).Shrink(0).FillHeight().
		Children(func() {
			ui.Column(c).FillWidth().FillHeight().Padding(10).Children(func() {
				a.settingsRailBody(c)
			})
		})
}

// settingsRailBody is shared by the open rail and the collapsed peek drawer.
func (a *App) settingsRailBody(c *ui.Context) {
	t := c.Theme()
	back := ui.ButtonBase(c).Label("close settings").FillWidth().Height(32).Radius(8).
		Padding(0, 8).Gap(7).AlignItems(ui.Center).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 1, 2, 0, ui.RGBA(31, 30, 28, 0.05)).Tooltip("Back to app (Esc)")
	back.Children(func() {
		ui.Icon(c, iconArrowLeft).FontSize(14).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, "Back to app").FontSize(12.5).TextColor(t.Text).SingleLine().Grow(1)
		ui.Text(c, "esc").Font("monospace").FontSize(10).TextColor(inkTertiaryColor(t)).Shrink(0)
	})
	if back.Hovered() {
		back.Background(t.SurfaceHover)
	}
	if back.Clicked() {
		a.closeSettings()
	}

	ui.Scroll(c).Label("settings nav").Grow(1).MinHeight(0).
		Padding(16, 0, 0, 0).Children(func() {
		var group string
		for _, section := range settingsSections {
			if section == settingsSectionAbout {
				continue
			}
			if g := section.group(); g != group {
				group = g
				ui.Text(c, group).FontSize(10.5).FontWeight(500).
					TextColor(inkTertiaryColor(t)).Padding(14, 8, 4, 8)
			}
			a.settingsNavRow(c, section)
		}
	})

	ui.Column(c).Label("settings foot").FillWidth().Height(30).Shrink(0).Children(func() {
		active := a.settingsForm.section == settingsSectionAbout
		b := ui.ButtonBase(c).Label("settings nav about").FillWidth().Height(30).Shrink(0).Radius(6).
			Padding(0, 8).Gap(9).AlignItems(ui.Center)
		b.Children(func() {
			iconColor := t.TextMuted
			weight := 400
			if active {
				iconColor, weight = t.Text, 600
			}
			ui.Icon(c, iconInfo).FontSize(15).TextColor(iconColor).Shrink(0)
			ui.Text(c, "About").FontSize(13).FontWeight(weight).TextColor(t.Text).SingleLine()
			ui.Spacer(c)
			ui.Text(c, "jijm "+a.runningVersion()).Font("monospace").FontSize(10).
				TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
		})
		switch {
		case active:
			b.Background(t.SurfacePressed)
		case b.Hovered():
			b.Background(ui.RGBA(33, 32, 28, 0.055))
		}
		if b.Clicked() {
			a.retractWorkbenchPeek()
			a.settingsForm.section = settingsSectionAbout
		}
	})
	ui.Box(c).FillWidth().Height(38).Shrink(0)
}

func (a *App) settingsNavRow(c *ui.Context, section settingsSection) {
	t := c.Theme()
	active := a.settingsForm.section == section
	b := ui.ButtonBase(c).Label("settings nav "+section.navLabel()).
		FillWidth().Height(30).Radius(6).Padding(0, 8).Gap(9).AlignItems(ui.Center)
	b.Children(func() {
		iconColor := t.TextMuted
		weight := 400
		if active {
			iconColor, weight = t.Text, 600
		}
		ui.Icon(c, section.icon()).FontSize(15).TextColor(iconColor).Shrink(0)
		ui.Text(c, section.title()).FontSize(13).FontWeight(weight).TextColor(t.Text).SingleLine().Grow(1)
	})
	switch {
	case active:
		b.Background(t.SurfacePressed)
	case b.Hovered():
		b.Background(ui.RGBA(33, 32, 28, 0.055))
	}
	if b.Clicked() {
		a.retractWorkbenchPeek()
		if a.settingsForm.section == settingsSectionProjects && section != settingsSectionProjects {
			a.leaveProjectSettings()
		}
		a.settingsForm.section = section
	}
}

// settingsFrame is the settings page's content: a 720 DIP centered column
// with the section title and its cards. The old dialog header and its own nav
// are gone; the band's tab and the rail carry those.
func (a *App) settingsFrame(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Label("settings frame").FillWidth().FillHeight().Justify(ui.Center).Children(func() {
		ui.Scroll(c).Label("settings content").FillHeight().FillWidth().MaxWidth(settingsContentWidth).
			Shrink(0).Children(func() {
			ui.Column(c).Label("settings form").FillWidth().Padding(26, 24, 28, 24).Gap(22).Children(func() {
				section := a.settingsForm.section
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Text(c, section.title()).FontSize(16).FontWeight(600).TextColor(t.Text)
					ui.Text(c, section.description()).FontSize(12).TextColor(t.TextMuted)
				})
				a.settingsSectionView(c, section)
			})
		})
	})
}

// settingsCard groups one section's rows on the raised paper the artboard
// uses for every settings surface.
func settingsCard(c *ui.Context, build func()) {
	t := c.Theme()
	ui.Column(c).Label("settings card").FillWidth().Clip().
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(ui.Hex("#E4E2DE")).
		Radius(12).Shadow(0, 1, 2, 0, ui.RGBA(31, 30, 28, 0.03)).
		Padding(0, 16).Children(build)
}

func (a *App) settingsSectionView(c *ui.Context, section settingsSection) {
	ui.Column(c).FillWidth().Gap(22).Children(func() {
		switch section {
		case settingsSectionAppearance:
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				settingsGroupHeading(c, "Model & theme")
				settingsCard(c, func() { a.settingsChoices(c) })
			})
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				settingsGroupHeading(c, "Fonts")
				settingsCard(c, func() { a.settingsFonts(c) })
			})
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				settingsGroupHeading(c, "Text size")
				settingsCard(c, func() { a.settingsTextSizes(c) })
			})
		case settingsSectionNotifications:
			settingsCard(c, func() { a.settingsNotifications(c) })
		case settingsSectionProjects:
			a.settingsProjects(c)
		case settingsSectionPaths:
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				settingsGroupHeading(c, "Program paths")
				settingsCard(c, func() { a.settingsProgramPaths(c) })
			})
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				settingsGroupHeading(c, "GitHub")
				settingsCard(c, func() { a.settingsGitHubPaths(c) })
			})
		case settingsSectionConnections:
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				settingsGroupHeading(c, "Mobile")
				settingsCard(c, func() { a.settingsMobile(c) })
			})
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				settingsGroupHeading(c, "Remote hosts")
				settingsCard(c, func() { a.settingsRemoteHosts(c) })
			})
		case settingsSectionAbout:
			settingsCard(c, func() { a.settingsAbout(c) })
		}
	})
}

func settingsGroupHeading(c *ui.Context, text string) {
	t := c.Theme()
	ui.Text(c, text).FontSize(12.5).FontWeight(600).TextColor(t.Text)
}

// settingsFormRow is the one label/control grid every settings page uses.
// The row is named after its control, after the control is built, so a
// lookup by that name reaches the control itself even when the row grows
// taller than one control, as a font row with its sample does.
func (a *App) settingsFormRow(c *ui.Context, id, label string, control func()) {
	t := c.Theme()
	row := ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).MinHeight(46).
		Padding(8, 0).BorderWidth(0, 0, 0.5, 0).BorderColor(ui.Hex("#EBE9E5")).Children(func() {
		ui.Text(c, label).Label(id + " label").FontSize(13).FontWeight(500).
			TextColor(t.Text).Width(a.settingsFormLabelWidth(c)).Shrink(0).SingleLine()
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(control)
	})
	row.Label(id)
}

func settingsFormHelp(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(11.5).TextColor(inkTertiaryColor(c.Theme())).FillWidth()
}

func (a *App) settingsAbout(c *ui.Context) {
	version := a.runningVersion()
	st := &a.updateCheck
	a.settingsFormRow(c, "settings version "+version, "Version", func() {
		ui.Text(c, version).FontSize(13).TextColor(c.Theme().Text).
			SingleLine().Label("settings version " + version)
	})
	a.settingsFormRow(c, "settings update", "Update", func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			btn := actionButton(c, actionNeutral, "Check for updates", "check for updates",
				"Check for updates · current version "+version, st.checking || st.installing || st.installed, func() { a.checkUpdates(st) })
			btn.BorderWidth(0.5).BorderColor(c.Theme().Border)
		})
		a.updateStatusRow(c, st, version)
	})
}
