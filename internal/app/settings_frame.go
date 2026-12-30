package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type settingsSection uint8

const (
	settingsSectionAppearance settingsSection = iota
	settingsSectionNotifications
	settingsSectionProjects
	settingsSectionMachines
	settingsSectionPaths
	settingsSectionConnections
	settingsSectionDeveloper
	settingsSectionAbout
)

var settingsSections = [...]settingsSection{
	settingsSectionAppearance,
	settingsSectionNotifications,
	settingsSectionProjects,
	settingsSectionMachines,
	settingsSectionPaths,
	settingsSectionConnections,
	settingsSectionDeveloper,
	settingsSectionAbout,
}

func (s settingsSection) title() string {
	switch s {
	case settingsSectionAppearance:
		return i18n.T("Appearance", "外观")
	case settingsSectionNotifications:
		return i18n.T("Notifications", "通知")
	case settingsSectionProjects:
		return i18n.T("Projects", "项目")
	case settingsSectionMachines:
		return i18n.T("Machines", "机器")
	case settingsSectionPaths:
		return i18n.T("Paths", "路径")
	case settingsSectionConnections:
		return i18n.T("Connections", "连接")
	case settingsSectionDeveloper:
		return i18n.T("Developer", "开发者")
	default:
		return i18n.T("About", "关于")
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
	case settingsSectionMachines:
		return "machines"
	case settingsSectionPaths:
		return "paths"
	case settingsSectionConnections:
		return "connections"
	case settingsSectionDeveloper:
		return "developer"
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
	case settingsSectionMachines:
		return jui.IconServer
	case settingsSectionPaths:
		return iconRoute
	case settingsSectionConnections:
		return iconPlug
	case settingsSectionDeveloper:
		return iconGear
	default:
		return iconInfo
	}
}

func (s settingsSection) description() string {
	switch s {
	case settingsSectionAppearance:
		return "Manage the default model, window theme, fonts and text size."
	case settingsSectionNotifications:
		return i18n.T("Alerts, sound, push.", "通知、音效、推送")
	case settingsSectionProjects:
		return "Manage projects, their machines and directories."
	case settingsSectionMachines:
		return i18n.T("Machines and the projects on each one.", "管理每台机器及其下面的项目")
	case settingsSectionPaths:
		return "Leave program paths blank to auto-detect."
	case settingsSectionConnections:
		return "Mobile access and remote host connections."
	case settingsSectionDeveloper:
		return "Developer tools, including the live motion tuning panel."
	default:
		return "jijm's version and runtime information."
	}
}

func (s settingsSection) group() string {
	switch s {
	case settingsSectionAppearance, settingsSectionNotifications:
		return "Personal"
	case settingsSectionProjects, settingsSectionMachines, settingsSectionPaths:
		return "Workspace"
	case settingsSectionConnections:
		return "Devices"
	case settingsSectionDeveloper:
		return "Developer"
	default:
		return ""
	}
}

const (
	settingsNavWidth      float32 = 176
	formLabelBase                 = 128
	settingsFormLabelBase float32 = 128
	settingsContentWidth  float32 = 760

	settingsFormMaxWidth float32 = 760

	settingsProjectsMaxWidth float32 = 960
)

var _ = formLabelBase

func settingsTextPrimary(t *ui.Theme) style.Color {
	return jui.SettingsTextPrimary(t)
}

func settingsTextSecondary(t *ui.Theme) style.Color {
	return jui.SettingsTextSecondary(t)
}

func settingsAccent(t *ui.Theme) style.Color {
	return jui.SettingsAccent(t)
}

func settingsSurface(t *ui.Theme) style.Color {
	return jui.SettingsSurface(t)
}

func settingsSurfaceHover(t *ui.Theme) style.Color {
	return jui.SettingsSurfaceHover(t)
}

func settingsIconBox[C style.ColorValue](ic *ui.SVG, color C) ui.Element {
	return ui.Box().Style(style.Width(18), style.Height(18), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
		ui.Icon(ic).Style(style.FontSize(15), style.TextColor(color))
	})
}

func settingsSectionHeader(title, _ string) {
	ui.Text(title).Style(style.FontSize(textSize(textInterface, 2)), style.FontWeight(600), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }))
}

func (a *App) settingsFormLabelWidth() float32 {
	avail := a.deskCardWidth(ui.Current().Size().Get().Width)
	if avail < 400 {
		return 76
	}
	if avail < 520 {
		return 88
	}
	return settingsFormLabelBase
}

func (a *App) settingsRailBody() {
	activeSection := sel(a, func() settingsSection { return a.settingsForm.section })
	activeAbout := sel(a, func() bool { return a.settingsForm.section == settingsSectionAbout })
	activeLang := sel(a, func() string { return string(i18n.Current()) })
	back := ui.ButtonBase().Label("close settings").Style(style.Width(style.Fill), style.Height(30), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space8), style.Gap(jui.Space8), style.Align(style.Center), style.Background(func() style.Color { return settingsSurface(ui.Current().Theme()) }), style.Hover(style.Background(style.Palette.SurfaceHover))).Tooltip(func() string {
		_ = activeLang.Get()
		return i18n.T("Back", "返回")
	})
	back.Children(func() {
		settingsIconBox(iconArrowLeft, func() style.Color { return settingsTextSecondary(ui.Current().Theme()) })
		ui.Text(func() string {
			_ = activeLang.Get()
			return i18n.T("Back", "返回")
		}).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(500), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.SingleLine(true), style.Grow(1))
	})
	back.OnClick(func() {
		a.closeSettings()
		a.publishUI()
	})

	ui.ScrollView().Label("settings nav").Style(style.Grow(1), style.MinHeight(0), style.Padding(jui.Space12, 0, 0, 0)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(jui.SpaceTight)).Children(func() {
			ui.Dynamic(func() {
				_ = activeLang.Get()
				section := activeSection.Get()
				var group string
				for _, item := range settingsSections {
					if item == settingsSectionAbout {
						continue
					}
					if g := item.group(); g != group {
						if group != "" {
							ui.Box().Style(style.Height(10))
						}
						group = g
					}
					a.settingsNavRow(item, item == section)
				}
			})
		})
	})

	ui.Column().Label("settings foot").Style(style.Width(style.Fill), style.NoShrink(true)).Children(func() {
		ui.Dynamic(func() {
			_ = activeLang.Get()
			active := activeAbout.Get()
			b := ui.ButtonBase().Label("settings nav about").Style(style.Width(style.Fill), style.Height(30), style.NoShrink(true), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space8), style.Gap(jui.Space8), style.Align(style.Center))
			if active {
				b.Style(style.Background(func() style.Color { return settingsSurface(ui.Current().Theme()) }))
			} else {
				b.Style(style.Hover(style.Background(style.Palette.SurfaceHover)))
			}
			b.Children(func() {
				iconColor := func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }
				weight := 400
				if active {
					iconColor, weight = func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }, 600
				}
				settingsIconBox(iconInfo, iconColor)
				ui.Text(i18n.T("About", "关于")).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(style.Weight(weight)), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.SingleLine(true))
			})
			b.OnClick(func() {
				a.settingsForm.section = settingsSectionAbout
				a.publishUI()
			})
		})
	})
}

func (a *App) settingsNavRow(section settingsSection, active bool) {
	t := ui.Current().Theme()
	b := ui.ButtonBase().Label("settings nav "+section.navLabel()).
		Style(style.Width(style.Fill), style.Height(30), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space8), style.Gap(jui.Space8), style.Align(style.Center))
	if active {
		b.Style(style.Background(settingsSurface(t)))
	} else {
		b.Style(style.Hover(style.Background(settingsSurfaceHover(t))))
	}
	b.Children(func() {
		iconColor := settingsTextSecondary(t)
		weight := 400
		if active {
			iconColor, weight = settingsTextPrimary(t), 600
		}
		settingsIconBox(section.icon(), iconColor)
		ui.Text(section.title()).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(style.Weight(weight)), style.TextColor(settingsTextPrimary(t)), style.SingleLine(true), style.Grow(1))
	})
	b.OnClick(func() {
		if a.settingsForm.section == settingsSectionProjects && section != settingsSectionProjects {
			a.leaveProjectSettings()
		}
		a.settingsForm.section = section
		a.publishUI()
	})
}

func (a *App) settingsFrame() {
	section := sel(a, func() settingsSection { return a.settingsForm.section })
	activeLang := sel(a, func() string { return string(i18n.Current()) })
	size := ui.Current().Size()
	compact := sel(a, func() bool { return a.historyHidden(size.Get().Width) })
	ui.Column().Label("settings frame").Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		ui.Show(compact, func() {
			ui.Row().Label("settings compact nav").Style(
				style.Width(style.Fill), style.Height(40), style.NoShrink(true),
				style.Padding(0, jui.Space8), style.Gap(jui.Space4), style.Align(style.Center),
				style.BorderWidth(0, 0, 0.5, 0), style.BorderColor(style.Palette.Border),
			).Children(func() {
				jui.IconButton(iconArrowLeft, "close settings", i18n.T("Back", "返回"), false, func() {
					a.closeSettings()
					a.publishUI()
				})
				ui.ScrollView().Style(
					style.Grow(1), style.MinWidth(0), style.Height(32),
					style.Direction(style.Horizontal), style.Overflow(style.ScrollX),
					style.Gap(jui.Space4), style.Align(style.Center),
				).Children(func() {
					ui.Dynamic(func() {
						_ = activeLang.Get()
						t := ui.Current().Theme()
						cur := section.Get()
						for _, item := range settingsSections {
							sec := item
							selected := sec == cur
							pill := ui.ButtonBase().Label("settings nav "+sec.navLabel()).Style(
								style.Height(26), style.NoShrink(true), style.Padding(0, jui.Space8),
								style.Radius(jui.RadiusSM), style.Align(style.Center), style.Justify(style.Center),
							)
							if selected {
								pill.Style(style.Background(settingsSurface(t)))
							} else {
								pill.Style(style.Hover(style.Background(settingsSurfaceHover(t))))
							}
							pill.Children(func() {
								fg := settingsTextSecondary(t)
								wt := style.Weight(400)
								if selected {
									fg, wt = settingsTextPrimary(t), style.Weight(600)
								}
								ui.Text(sec.title()).Style(style.FontSize(textSize(textInterface, -1)), style.FontWeight(wt), style.TextColor(fg), style.SingleLine(true))
							})
							pill.OnClick(func() {
								if a.settingsForm.section == settingsSectionProjects && sec != settingsSectionProjects {
									a.leaveProjectSettings()
								}
								a.settingsForm.section = sec
								a.publishUI()
							})
						}
					})
				})
			})
		})
		ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Justify(style.Center)).Children(func() {
			ui.ScrollView().Label("settings content").Style(style.Height(style.Fill), style.Width(style.Fill), style.MaxWidth(settingsContentWidth), style.MinWidth(0), style.Grow(1)).Children(func() {
				ui.Column().Label("settings form").Style(style.Width(style.Fill), style.Padding(func() style.Edges {
					top := float32(24)
					if a.historyHidden(size.Get().Width) {
						top = 12
					}
					horiz := float32(28)
					if a.deskCardWidth(size.Get().Width) < 480 {
						horiz = 12
					}
					return style.Pad(top, horiz, 36, horiz)
				}), style.Gap(jui.Space20)).Children(func() {
					ui.Dynamic(func() {
						_ = activeLang.Get()
						t := ui.Current().Theme()
						current := section.Get()
						ui.Text(current.title()).Style(style.FontSize(textSize(textInterface, 2)), style.FontWeight(600), style.TextColor(settingsTextPrimary(t)))
						a.settingsSectionView(current)
					})
				})
			})
		})
	})
}

func settingsCard(build func()) {
	ui.Column().Label("settings card").Style(style.Width(style.Fill), style.Gap(0), style.Padding(0), style.Radius(jui.RadiusSM), style.Background(func() style.Color { return jui.GroupSurface(ui.Current().Theme()) }), style.Overflow(style.Clip)).Children(build)
}

func (a *App) settingsSectionView(section settingsSection) {
	ui.Column().Key("settings-section-"+section.navLabel()).Style(jui.PageInMotion(), style.Width(style.Fill), style.Gap(jui.Space20)).Children(func() {
		switch section {
		case settingsSectionAppearance:
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Language & theme", "语言与外观"))
				settingsCard(func() { a.settingsChoices() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Font size", "字号"))
				settingsCard(func() { a.settingsTextSizes() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Fonts", "字体"))
				settingsCard(func() { a.settingsFonts() })
			})
		case settingsSectionNotifications:
			settingsCard(func() { a.settingsNotifications() })
		case settingsSectionProjects:
			a.settingsProjects()
		case settingsSectionMachines:
			a.settingsMachines()
		case settingsSectionPaths:
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Paths", "路径"))
				settingsCard(func() { a.settingsProgramPaths() })
			})
		case settingsSectionConnections:
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Mobile", "移动端"))
				settingsCard(func() { a.settingsMobile() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Screen Cast", "投屏"))
				settingsCard(func() { a.settingsCastingPermissions() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Remote hosts", "远端 host"))
				settingsCard(func() { a.settingsRemoteHosts() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Paper (Skill / MCP)", "纸面接入"))
				settingsCard(func() { a.settingsPaperIntegration() })
			})
		case settingsSectionDeveloper:
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Developer mode", "开发者模式"))
				settingsCard(func() { a.settingsDeveloper() })
			})
		case settingsSectionAbout:
			settingsCard(func() { a.settingsAbout() })
		}
	})
}

func settingsGroupHeading(text string) {
	ui.Text(text).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(600), style.TextColor(func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }))
}

func (a *App) settingsFormRow(id, label string, control func()) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space16), style.Align(style.Center), style.MinHeight(44), style.Padding(jui.Space12, jui.Space16), style.BorderWidth(0, 0, 0.5, 0), style.BorderColor(style.Palette.Border)).Group().Label(id).Children(func() {
		ui.Text(label).Label(id+" label").Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(500), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.Width(func() float32 { return a.settingsFormLabelWidth() }), style.NoShrink(true), style.SingleLine(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(jui.Space8)).Children(control)
	})
}

func settingsFormHelpMemo(text *ui.Memo[string]) {
	ui.Show(func() bool { return text.Get() != "" }, func() {
		ui.Text(text).Style(style.FontSize(textSize(textInterface, -1.5)), style.TextColor(func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }), style.Width(style.Fill))
	})
}

func (a *App) settingsAbout() {
	version := sel(a, func() string { return a.runningVersion() })
	versionText := func() string { return version.Get() }
	st := &a.updateCheck
	a.settingsFormRow("settings version "+version.Peek(), i18n.T("Version", "版本"), func() {
		ui.Text(versionText).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -0.5)), style.TextColor(func() style.Color { return settingsTextPrimary(ui.Current().Theme()) }), style.SingleLine(true)).
			Label(func() string { return "settings version " + versionText() })
	})
	a.settingsFormRow("settings update", i18n.T("Update", "更新"), func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
			btn := actionButton(actionNeutral, i18n.T("Check updates", "检查更新"), "check for updates",
				i18n.Tf("Current: %s", "当前 %s", version.Peek()), st.checking || st.installing || st.installed, func() { a.checkUpdates(st) })
			btn.Style(style.Height(28), style.Padding(0, jui.Space12), style.Radius(jui.RadiusSM), style.Background(func() style.Color { return settingsSurface(ui.Current().Theme()) }), style.Hover(style.Background(style.Palette.SurfaceHover)))
			btn.Disabled(sel(a, func() bool { return st.checking || st.installing || st.installed }))
			a.updateStatusRow(st, version.Peek())
		})
	})
}

func (a *App) settingsCastingPermissions() {
	row := func(id, title, detail, permission string) {
		a.settingsFormRow(id, title, func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
				ui.Text(detail).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(func() style.Color { return settingsTextSecondary(ui.Current().Theme()) }), style.Grow(1), style.MinWidth(0))
				btn := actionButton(actionNeutral, i18n.T("Guide", "授权"), id+" guide", detail, false, func() {
					a.openHostPermissionGuide(permission)
				})
				btn.Style(style.Height(28), style.Padding(0, jui.Space12), style.Radius(jui.RadiusSM), style.Background(func() style.Color { return settingsSurface(ui.Current().Theme()) }), style.Hover(style.Background(style.Palette.SurfaceHover)))
			})
		})
	}
	row("cast permission screen recording", i18n.T("Screen Recording", "录屏"),
		i18n.T("Drag jijm 投屏; auto-restarts.", "拖入「jijm 投屏」自动重启。"),
		"screen-recording")
	row("cast permission accessibility", i18n.T("Accessibility", "辅助功能"),
		i18n.T("Input; else watch only.", "操控；否则只看。"),
		"control")
}
