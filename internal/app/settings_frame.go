package app

import (
	"github.com/egoist/mygo/style"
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

func settingsSectionHeader(title, description string) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		ui.Text(title).Style(style.FontSize(16), style.FontWeight(600), style.TextColor(style.Palette.Text))
		ui.Text(description).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
	})
}

func (a *App) settingsFormLabelWidth() float32 {
	width := ui.Current().Size().Get().Width
	if width-a.sidebarWidth-1 < 520 {
		return 88
	}
	return settingsFormLabelBase
}

// settingsRail is the workbench rail while Settings is the active tab: the
// same 224 DIP column, turned into settings navigation.
func (a *App) settingsRail(base *ui.Theme) {
	ui.Themed(workbenchRailAppearance(base)).Label("settings rail").
		Style(style.Width(workbenchRailWidth), style.NoShrink(true), style.Height(style.Fill)).
		Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(10)).Children(func() {
				a.settingsRailBody()
			})
		})
}

// settingsRailBody is shared by the open rail and the collapsed peek drawer.
func (a *App) settingsRailBody() {
	c := ui.Current()
	t := c.Theme()
	activeSection := sel(a, func() settingsSection { return a.settingsForm.section })
	activeAbout := sel(a, func() bool { return a.settingsForm.section == settingsSectionAbout })
	back := ui.ButtonBase().Label("close settings").Style(style.Width(style.Fill), style.Height(32), style.Radius(8), style.Padding(0, 8), style.Gap(7), style.Align(style.Center), style.Background(raisedSurface(t)), style.BorderWidth(0.5), style.BorderColor(style.Palette.
		Border), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: style.RGBA(31, 30, 28, 0.05)}), style.Hover(style.Background(style.Palette.SurfaceHover))).Tooltip("Back to app (Esc)")
	back.Children(func() {
		ui.Icon(iconArrowLeft).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Text("Back to app").Style(style.FontSize(12.5), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1))
		ui.Text("esc").Style(style.Font("monospace"), style.FontSize(10), style.TextColor(inkTertiaryColor(t)), style.NoShrink(true))
	})
	back.OnClick(func() {
		a.closeSettings()
		a.publishUI()
	})

	ui.ScrollView().Label("settings nav").Style(style.Grow(1), style.MinHeight(0), style.Padding(16, 0, 0, 0)).Children(func() {
		ui.Dynamic(func() {
			section := activeSection.Get()
			var group string
			for _, item := range settingsSections {
				if item == settingsSectionAbout {
					continue
				}
				if g := item.group(); g != group {
					group = g
					ui.Text(group).Style(style.FontSize(10.5), style.FontWeight(500), style.TextColor(inkTertiaryColor(t)), style.Padding(14, 8, 4, 8))
				}
				a.settingsNavRow(item, item == section)
			}
		})
	})

	ui.Column().Label("settings foot").Style(style.Width(style.Fill), style.Height(30), style.NoShrink(true)).Children(func() {
		ui.Dynamic(func() {
			active := activeAbout.Get()
			b := ui.ButtonBase().Label("settings nav about").Style(style.Width(style.Fill), style.Height(30), style.NoShrink(true), style.Radius(6), style.Padding(0, 8), style.Gap(9), style.Align(style.Center))
			if active {
				b.Style(style.Background(style.Palette.SurfacePressed))
			} else {
				b.Style(style.Hover(style.Background(style.RGBA(33, 32, 28, 0.055))))
			}
			b.Children(func() {
				iconColor := style.Palette.TextMuted
				weight := 400
				if active {
					iconColor, weight = style.Palette.Text, 600
				}
				ui.Icon(iconInfo).Style(style.FontSize(15), style.TextColor(iconColor), style.NoShrink(true))
				ui.Text("About").Style(style.FontSize(13), style.FontWeight(style.Weight(weight)), style.TextColor(style.Palette.Text), style.SingleLine(true))
				ui.Spacer()
				ui.Text(func() string { return "jijm " + a.runningVersion() }).Style(style.Font("monospace"), style.FontSize(10), style.TextColor(inkTertiaryColor(t)), style.SingleLine(true), style.NoShrink(true))
			})
			b.OnClick(func() {
				a.retractWorkbenchPeek()
				a.settingsForm.section = settingsSectionAbout
				a.publishUI()
			})
		})
	})
	ui.Box().Style(style.Width(style.Fill), style.Height(38), style.NoShrink(true))
}

func (a *App) settingsNavRow(section settingsSection, active bool) {
	b := ui.ButtonBase().Label("settings nav "+section.navLabel()).
		Style(style.Width(style.Fill), style.Height(30), style.Radius(6), style.Padding(0, 8), style.Gap(9), style.Align(style.Center))
	if active {
		b.Style(style.Background(style.Palette.SurfacePressed))
	} else {
		b.Style(style.Hover(style.Background(style.RGBA(33, 32, 28, 0.055))))
	}
	b.Children(func() {
		iconColor := style.Palette.TextMuted
		weight := 400
		if active {
			iconColor, weight = style.Palette.Text, 600
		}
		ui.Icon(section.icon()).Style(style.FontSize(15), style.TextColor(iconColor), style.NoShrink(true))
		ui.Text(section.title()).Style(style.FontSize(13), style.FontWeight(style.Weight(weight)), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1))
	})
	b.OnClick(func() {
		a.retractWorkbenchPeek()
		if a.settingsForm.section == settingsSectionProjects && section != settingsSectionProjects {
			a.leaveProjectSettings()
		}
		a.settingsForm.section = section
		a.publishUI()
	})
}

// settingsFrame is the settings page's content: a 720 DIP centered column
// with the section title and its cards. The old dialog header and its own nav
// are gone; the band's tab and the rail carry those.
func (a *App) settingsFrame() {
	section := sel(a, func() settingsSection { return a.settingsForm.section })
	ui.Row().Label("settings frame").Style(style.Width(style.Fill), style.Height(style.Fill), style.Justify(style.Center)).Children(func() {
		ui.ScrollView().Label("settings content").Style(style.Height(style.Fill), style.Width(style.Fill), style.MaxWidth(settingsContentWidth), style.NoShrink(true)).Children(func() {
			ui.Column().Label("settings form").Style(style.Width(style.Fill), style.Padding(26, 24, 28, 24), style.Gap(22)).Children(func() {
				ui.Dynamic(func() {
					current := section.Get()
					ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
						ui.Text(current.title()).Style(style.FontSize(16), style.FontWeight(600), style.TextColor(style.Palette.Text))
						ui.Text(current.description()).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
					})
					a.settingsSectionView(current)
				})
			})
		})
	})
}

// settingsCard groups one section's rows on the raised paper the artboard
// uses for every settings surface.
func settingsCard(build func()) {
	c := ui.Current()
	t := c.Theme()
	ui.Column().Label("settings card").Style(style.Width(style.Fill), style.Overflow(style.Clip), style.Background(raisedSurface(t)), style.BorderWidth(0.5), style.BorderColor(style.Hex("#E4E2DE")), style.Radius(12), style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: style.RGBA(31, 30, 28, 0.03)}), style.Padding(0, 16)).Children(build)
}

func (a *App) settingsSectionView(section settingsSection) {
	ui.Column().Style(style.Width(style.Fill), style.Gap(22)).Children(func() {
		switch section {
		case settingsSectionAppearance:
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsGroupHeading("Model & theme")
				settingsCard(func() { a.settingsChoices() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsGroupHeading("Fonts")
				settingsCard(func() { a.settingsFonts() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsGroupHeading("Text size")
				settingsCard(func() { a.settingsTextSizes() })
			})
		case settingsSectionNotifications:
			settingsCard(func() { a.settingsNotifications() })
		case settingsSectionProjects:
			a.settingsProjects()
		case settingsSectionPaths:
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsGroupHeading("Program paths")
				settingsCard(func() { a.settingsProgramPaths() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsGroupHeading("GitHub")
				settingsCard(func() { a.settingsGitHubPaths() })
			})
		case settingsSectionConnections:
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsGroupHeading("Mobile")
				settingsCard(func() { a.settingsMobile() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				settingsGroupHeading("Remote hosts")
				settingsCard(func() { a.settingsRemoteHosts() })
			})
		case settingsSectionAbout:
			settingsCard(func() { a.settingsAbout() })
		}
	})
}

func settingsGroupHeading(text string) {
	ui.Text(text).Style(style.FontSize(12.5), style.FontWeight(600), style.TextColor(style.Palette.Text))
}

// settingsFormRow is the one label/control grid every settings page uses.
// The row is named after its control, after the control is built, so a
// lookup by that name reaches the control itself even when the row grows
// taller than one control, as a font row with its sample does.
func (a *App) settingsFormRow(id, label string, control func()) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(16), style.Align(style.Center), style.MinHeight(46), style.Padding(8, 0), style.BorderColor(style.Hex("#EBE9E5")), style.BorderWidth(0, 0, 0.5, 0)).Label(id).Children(func() {
		ui.Text(label).Label(id+" label").Style(style.FontSize(13), style.FontWeight(500), style.TextColor(style.Palette.
			Text), style.Width(func() float32 { return a.settingsFormLabelWidth() }), style.NoShrink(true), style.SingleLine(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(4)).Children(control)
	})
}

func settingsFormHelp(text string) {
	ui.Text(text).Style(style.FontSize(11.5), style.TextColor(func() style.Color { return inkTertiaryColor(ui.Current().Theme()) }), style.Width(style.Fill))
}

func settingsFormHelpMemo(text *ui.Memo[string]) {
	ui.Show(func() bool { return text.Get() != "" }, func() {
		ui.Text(text).Style(style.FontSize(11.5), style.TextColor(func() style.Color { return inkTertiaryColor(ui.Current().Theme()) }), style.Width(style.Fill))
	})
}

func (a *App) settingsAbout() {
	version := sel(a, func() string { return a.runningVersion() })
	versionText := func() string { return version.Get() }
	st := &a.updateCheck
	a.settingsFormRow("settings version "+version.Peek(), "Version", func() {
		ui.Text(versionText).Style(style.FontSize(13), style.TextColor(style.Palette.Text), style.SingleLine(true)).
			Label(func() string { return "settings version " + versionText() })
	})
	a.settingsFormRow("settings update", "Update", func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
			btn := actionButton(actionNeutral, "Check for updates", "check for updates",
				"Check for updates · current version "+version.Peek(), st.checking || st.installing || st.installed, func() { a.checkUpdates(st) })
			btn.Style(style.BorderWidth(0.5), style.BorderColor(style.Palette.Border))
			btn.Disabled(sel(a, func() bool { return st.checking || st.installing || st.installed }))
			a.updateStatusRow(st, version.Peek())
		})
	})
}
