package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobileSettingsBody() {
	pairSig := a.bindString(&a.mobileUI.pairInput)
	pairErr := sel(a, func() string { return a.mobileUI.pairErr })
	themePref := sel(a, func() string { return a.cfg.themePreference() })
	langPref := sel(a, func() string { return a.cfg.languagePreference() })
	notifSig := ui.NewSignal(a.cfg.notificationsEnabled())

	ui.ScrollView().Label("mobile.settings").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(640), s.Padding(jui.Space16, jui.Space4, jui.Space40, jui.Space4), s.Gap(jui.Space20)).Children(func() {
			// Paired hosts.
			rev := a.mobileUIRev()
			mobileSectionGroup(i18n.T("Paired Macs", "已配对主机"), func() {
				ui.Dynamic(func() {
					rev.Get()
					hosts := a.remoteHostStates()
					if len(hosts) == 0 {
						ui.Text(i18n.T("No Mac paired yet.", "尚未配对任何 Mac 主机。")).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted))
					}
					for i, h := range hosts {
						if i > 0 {
							mobileHairline(0)
						}
						host := h
						name := host.Name
						if name == "" {
							name = host.HostID
						}
						addr := strings.Join(host.Addrs, ", ")
						ui.Column().Style(s.Width(s.Fill), s.Padding(jui.SpaceTight, 0), s.Gap(jui.Space4)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
								ui.Text(name).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(14), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
								ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
									ui.Box().Style(s.Width(7), s.Height(7), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(func() s.Color {
										if host.Connected {
											return s.Palette.Success
										}
										return s.Palette.Danger
									}))
									statusText := i18n.T("Offline", "离线")
									if host.Connected {
										statusText = i18n.T("Online", "在线")
									}
									ui.Text(statusText).Style(mobileFontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
								})
							})
							ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
									if addr != "" {
										ui.Text(addr).Style(s.Font("monospace"), mobileMonoFontSize(11.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
									}
									if host.LastError != "" && !host.Connected {
										ui.Text(host.LastError).Style(mobileFontSize(12), s.TextColor(s.Palette.Danger))
									}
								})
								more := ui.ButtonBase().Label("settings.host.more."+host.HostID).Tooltip(i18n.T("Host actions", "主机操作")).Style(
									s.Width(30), s.Height(30), s.Radius(jui.RadiusSM), s.NoShrink(true),
									s.Align(s.Center), s.Justify(s.Center),
									s.Hover(s.Background(s.Palette.SurfacePressed)),
								).PopoverMenuButton(func(m *ui.Menu) {
									m.Style(jui.MenuStyleForPlacement(ui.Placement{Align: s.End}))
									m.Item(i18n.T("Reconnect", "重连")).Icon(jui.MenuIcon(jui.IconRefresh)).OnClick(a.mobileReconnectAll)
									m.Separator()
									m.Item(i18n.T("Remove", "移除")).Icon(jui.MenuIcon(jui.IconTrash)).Danger().OnClick(func() {
										a.mobileUI.confirmRemoveHostID = host.HostID
										a.publishUI()
									})
								}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.End}})
								more.Children(func() {
									ui.Icon(jui.IconMore).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
								})
							})
							if a.mobileUI.confirmRemoveHostID == host.HostID {
								ui.Column().Style(
									s.Width(s.Fill), s.Padding(jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
									s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
								).Children(func() {
									ui.Text(i18n.Tf("Remove %s from this device?", "从此设备移除「%s」？", name)).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Text))
									ui.Row().Style(s.Gap(jui.Space8), s.Justify(s.End)).Children(func() {
										a.mobilePillButton(i18n.T("Cancel", "取消"), "settings.host.removeCancel", false, func() {
											a.mobileUI.confirmRemoveHostID = ""
											a.publishUI()
										}).Style(s.Height(30), s.Padding(0, jui.Space12))
										confirmBtn := ui.ButtonBase().Label("settings.host.removeConfirm").Style(
											s.Height(30), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.NoShrink(true),
											s.Align(s.Center), s.Justify(s.Center),
											s.Background(s.Palette.Danger),
										)
										confirmBtn.Children(func() {
											ui.Text(i18n.T("Remove", "移除")).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Background), s.SingleLine(true))
										})
										confirmBtn.OnClick(func() {
											id := host.HostID
											a.mobileUI.confirmRemoveHostID = ""
											a.mobileRemoveHost(id)
										})
									})
								})
							}
						})
					}
				})
				mobileHairline(0)
				ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
					a.mobilePillButton(i18n.T("Scan QR Code", "扫码配对"), "settings.scanQR", true, func() {
						a.mobileUI.qrOpen = true
						a.publishUI()
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
					ui.TextInput(pairSig).Label("settings.pairField").Placeholder("jijm://pair?...").
						Style(s.Grow(1), s.MinWidth(0), s.Height(36), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
							s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
							mobileFontSize(13))
					a.mobilePillButton(i18n.T("Pair", "配对"), "settings.pairSubmit", false, func() {
						a.HandleIncomingPairingURL(a.mobileUI.pairInput)
					}).Style(s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }))
				})
				ui.Show(sel(a, func() bool { return pairErr.Get() != "" }), func() {
					ui.Text(pairErr).Style(mobileFontSize(12.5), s.TextColor(s.Palette.Danger))
				})
			})

			// Preferences (merged Appearance, Language, Notifications).
			mobileSectionGroup(i18n.T("Preferences", "偏好设置"), func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
					ui.Text(i18n.T("Appearance", "外观")).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
					mobileSegmentedTrack("settings.theme", []mobileChoice{
						{"light", i18n.T("Light", "浅色")},
						{"dark", i18n.T("Dark", "深色")},
						{"system", i18n.T("System", "跟随系统")},
					}, themePref.Get, a.mobileSetTheme)
				})
				mobileHairline(0)
				ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
					ui.Text(i18n.T("Language", "语言")).Style(mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
					mobileSegmentedTrack("settings.lang", []mobileChoice{
						{"zh-CN", "中文"},
						{"en", "English"},
						{"system", i18n.T("System", "跟随系统")},
					}, langPref.Get, a.mobileSetLanguage)
				})
				mobileHairline(0)
				a.mobileTextSizeSettings()
				mobileHairline(0)
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
						ui.Icon(jui.IconBell).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
						ui.Text(i18n.T("Local notifications", "本地通知")).Style(mobileFontSize(14), s.TextColor(s.Palette.Text))
					})
					ui.Switch(notifSig, "").Label("settings.notifications").OnChange(func() {
						a.mobileSetNotifications(notifSig.Peek())
					})
				})
			})

			// Developer: the same switch as the desktop settings page. It
			// reveals the floating motion tuning panel (MobileView mounts it),
			// which writes the live motion tokens the helpers read.
			mobileSectionGroup(i18n.T("Developer", "开发者"), func() {
				dev := ui.NewSignal(a.cfg.DeveloperMode)
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
						ui.Text(i18n.T("Motion tuning panel", "动效调参面板")).Style(mobileFontSize(14), s.TextColor(s.Palette.Text))
						ui.Text(i18n.T("Tune entrances live, replay the current element, and copy the motion tokens back into code.", "实时调整入场动效、重播当前元素，并把令牌复制回代码。")).Style(mobileFontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					ui.Switch(dev, "").Label("settings.developerMode").OnChange(func() {
						on := dev.Peek()
						a.cfg.DeveloperMode = on
						a.motionTuner.open = on
						queueSettings(func(st *settingsState) { st.DeveloperMode = on })
						a.publishUI()
					})
				})
			})

			// Quiet About footer (no box, no heading).
			ui.Column().Style(s.Width(s.Fill), s.Padding(0, jui.Space12), s.Gap(jui.Space4)).Children(func() {
				ui.Text("jijm mobile · Unified MyGo Client").Style(mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted))
				ui.Text(i18n.T("Shared Go core & UI across macOS, iPadOS, and iOS.", "macOS、iPadOS 与 iOS 共享 Go 核心与界面。")).Style(mobileFontSize(12), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}
