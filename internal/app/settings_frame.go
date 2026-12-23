package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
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
	settingsSectionDeveloper
	settingsSectionAbout
)

var settingsSections = [...]settingsSection{
	settingsSectionAppearance,
	settingsSectionNotifications,
	settingsSectionProjects,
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
		return i18n.T("System notifications, completion sound and phone push.", "系统通知、完成音效和手机推送。")
	case settingsSectionProjects:
		return "Manage projects, their machines and directories."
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
	case settingsSectionProjects, settingsSectionPaths:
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
	// settingsFormMaxWidth keeps the archive page's geometry beside the
	// settings column.
	settingsFormMaxWidth float32 = 760
	// settingsProjectsMaxWidth lets the project rows and their forms use the
	// extra width Settings has over the old projects dialog.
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

// settingsIconBox places a 15px icon inside an 18x18 transparent box, matching workbench rail rows.
func settingsIconBox[C style.ColorValue](ic *ui.SVG, color C) ui.Element {
	return ui.Box().Style(style.Width(18), style.Height(18), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
		ui.Icon(ic).Style(style.FontSize(15), style.TextColor(color))
	})
}

func settingsSectionHeader(title, _ string) {
	t := ui.Current().Theme()
	ui.Text(title).Style(style.FontSize(textSize(textInterface, 2)), style.FontWeight(600), style.TextColor(settingsTextPrimary(t)))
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
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(jui.Space12, jui.Space12, jui.Space12, jui.Space12)).Children(func() {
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
	activeLang := sel(a, func() string { return string(i18n.Current()) })
	back := ui.ButtonBase().Label("close settings").Style(style.Width(style.Fill), style.Height(30), style.Radius(jui.RadiusSM), style.Padding(0, jui.Space8), style.Gap(jui.Space8), style.Align(style.Center), style.Background(settingsSurface(t)), style.Hover(style.Background(settingsSurfaceHover(t)))).Tooltip(func() string {
		_ = activeLang.Get()
		return i18n.T("Back to app (Esc)", "返回应用 (Esc)")
	})
	back.Children(func() {
		settingsIconBox(iconArrowLeft, settingsTextSecondary(t))
		ui.Text(func() string {
			_ = activeLang.Get()
			return i18n.T("Back to app", "返回应用")
		}).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(500), style.TextColor(settingsTextPrimary(t)), style.SingleLine(true), style.Grow(1))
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
				settingsIconBox(iconInfo, iconColor)
				ui.Text(i18n.T("About", "关于")).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(style.Weight(weight)), style.TextColor(settingsTextPrimary(t)), style.SingleLine(true))
			})
			b.OnClick(func() {
				a.retractWorkbenchPeek()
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
		a.retractWorkbenchPeek()
		if a.settingsForm.section == settingsSectionProjects && section != settingsSectionProjects {
			a.leaveProjectSettings()
		}
		a.settingsForm.section = section
		a.publishUI()
	})
}

// settingsFrame is the settings page's content: a 760 DIP centered column
// matching workbench typography and card spacing.
func (a *App) settingsFrame() {
	section := sel(a, func() settingsSection { return a.settingsForm.section })
	activeLang := sel(a, func() string { return string(i18n.Current()) })
	size := ui.Current().Size()
	ui.Row().Label("settings frame").Style(style.Width(style.Fill), style.Height(style.Fill), style.Justify(style.Center)).Children(func() {
		ui.ScrollView().Label("settings content").Style(style.Height(style.Fill), style.Width(style.Fill), style.MaxWidth(settingsContentWidth), style.NoShrink(true)).Children(func() {
			ui.Column().Label("settings form").Style(style.Width(style.Fill), style.Padding(func() style.Edges {
				horiz := float32(28)
				if float32(size.Get().Width)-a.sidebarWidth-1 < 480 {
					horiz = 12
				}
				return style.Pad(24, horiz, 36, horiz)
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
}

// settingsCard groups a section's rows inside a borderless pale-fill block
// separated by 0.5px hairline dividers.
func settingsCard(build func()) {
	t := ui.Current().Theme()
	ui.Column().Label("settings card").Style(style.Width(style.Fill), style.Gap(0), style.Padding(0), style.Radius(jui.RadiusSM), style.Background(jui.GroupSurface(t)), style.Overflow(style.Clip)).Children(build)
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
				settingsGroupHeading(i18n.T("Fonts", "字体"))
				settingsCard(func() { a.settingsFonts() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Font size", "字号"))
				settingsCard(func() { a.settingsTextSizes() })
			})
		case settingsSectionNotifications:
			settingsCard(func() { a.settingsNotifications() })
		case settingsSectionProjects:
			a.settingsProjects()
		case settingsSectionPaths:
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Program paths", "程序位置"))
				settingsCard(func() { a.settingsProgramPaths() })
			})
		case settingsSectionConnections:
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Mobile", "移动端"))
				settingsCard(func() { a.settingsMobile() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Screen casting permissions", "投屏权限"))
				settingsCard(func() { a.settingsCastingPermissions() })
			})
			ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Children(func() {
				settingsGroupHeading(i18n.T("Remote hosts", "远端 host"))
				settingsCard(func() { a.settingsRemoteHosts() })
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
	t := ui.Current().Theme()
	ui.Text(text).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(600), style.TextColor(settingsTextSecondary(t)))
}

// settingsFormRow is the one label/control grid every settings page uses,
// separated by a hairline divider matching Linear's settings rows.
func (a *App) settingsFormRow(id, label string, control func()) {
	t := ui.Current().Theme()
	ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space16), style.Align(style.Center), style.MinHeight(44), style.Padding(jui.Space12, jui.Space16), style.BorderWidth(0, 0, 0.5, 0), style.BorderColor(t.Border)).Group().Label(id).Children(func() {
		ui.Text(label).Label(id+" label").Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(500), style.TextColor(settingsTextPrimary(t)), style.Width(func() float32 { return a.settingsFormLabelWidth() }), style.NoShrink(true), style.SingleLine(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(jui.Space8)).Children(control)
	})
}

func settingsFormHelp(text string) {
	t := ui.Current().Theme()
	ui.Text(text).Style(style.FontSize(textSize(textInterface, -1.5)), style.TextColor(settingsTextSecondary(t)), style.Width(style.Fill))
}

func settingsFormHelpMemo(text *ui.Memo[string]) {
	t := ui.Current().Theme()
	ui.Show(func() bool { return text.Get() != "" }, func() {
		ui.Text(text).Style(style.FontSize(textSize(textInterface, -1.5)), style.TextColor(settingsTextSecondary(t)), style.Width(style.Fill))
	})
}

func (a *App) settingsAbout() {
	t := ui.Current().Theme()
	version := sel(a, func() string { return a.runningVersion() })
	versionText := func() string { return version.Get() }
	st := &a.updateCheck
	a.settingsFormRow("settings version "+version.Peek(), i18n.T("Version", "版本"), func() {
		ui.Text(versionText).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -0.5)), style.TextColor(settingsTextPrimary(t)), style.SingleLine(true)).
			Label(func() string { return "settings version " + versionText() })
	})
	a.settingsFormRow("settings update", i18n.T("Update", "更新"), func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
			btn := actionButton(actionNeutral, i18n.T("Check for updates", "检查更新"), "check for updates",
				i18n.Tf("Check for updates · current version %s", "检查更新 · 当前版本 %s", version.Peek()), st.checking || st.installing || st.installed, func() { a.checkUpdates(st) })
			btn.Style(style.Height(28), style.Padding(0, jui.Space12), style.Radius(jui.RadiusSM), style.Background(settingsSurface(t)), style.Hover(style.Background(settingsSurfaceHover(t))))
			btn.Disabled(sel(a, func() bool { return st.checking || st.installing || st.installed }))
			a.updateStatusRow(st, version.Peek())
		})
	})
}

// settingsCastingPermissions guides the user to the two macOS permissions
// the phone's screen cast uses: Screen Recording for the picture and
// Accessibility for pointer and keyboard control.
func (a *App) settingsCastingPermissions() {
	t := ui.Current().Theme()
	row := func(id, title, detail, permission string) {
		a.settingsFormRow(id, title, func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
				ui.Text(detail).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(settingsTextSecondary(t)), style.Grow(1), style.MinWidth(0))
				btn := actionButton(actionNeutral, i18n.T("Open guide", "引导授权"), id+" guide", detail, false, func() {
					a.openHostPermissionGuide(permission)
				})
				btn.Style(style.Height(28), style.Padding(0, jui.Space12), style.Radius(jui.RadiusSM), style.Background(settingsSurface(t)), style.Hover(style.Background(settingsSurfaceHover(t))))
			})
		})
	}
	row("cast permission screen recording", i18n.T("Screen Recording", "屏幕录制"),
		i18n.T("Shows the Mac screen on the phone. Drag jijm 投屏 into the list in System Settings; the host restarts after a grant.", "允许手机查看这台 Mac 的画面。在系统设置中把“jijm 投屏”拖入列表，授权后会自动重启投屏。"),
		"screen-recording")
	row("cast permission accessibility", i18n.T("Accessibility", "辅助功能"),
		i18n.T("Lets the phone click and type on the Mac; without it screen cast is watch-only.", "允许手机在 Mac 上点击和输入；未授权时投屏只能观看。"),
		"control")
}
