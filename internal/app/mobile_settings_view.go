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
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(640), s.Padding(16, 16, 36, 16), s.Gap(18)).Children(func() {
			// Paired hosts.
			rev := a.mobileUIRev()
			a.mobileSettingsSection(i18n.T("Paired Macs", "已配对主机"), func() {
				ui.Dynamic(func() {
					rev.Get()
					hosts := a.remoteHostStates()
					if len(hosts) == 0 {
						ui.Text(i18n.T("No Mac paired yet.", "尚未配对任何 Mac 主机。")).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
					}
					for _, h := range hosts {
						host := h
						name := host.Name
						if name == "" {
							name = host.HostID
						}
						addr := strings.Join(host.Addrs, ", ")
						ui.Column().Style(
							s.Width(s.Fill), s.Padding(10, 12), s.Radius(9), s.Gap(6),
							s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						).Children(func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), s.Background(func() s.Color {
									if host.Connected {
										return s.Hex("#16a34a")
									}
									return s.Palette.Danger
								}))
								ui.Text(name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(14), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
								ui.Text(func() string {
									if host.Connected {
										return i18n.T("Online", "在线")
									}
									return i18n.T("Offline", "离线")
								}()).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
							})
							if addr != "" {
								ui.Text(addr).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
							}
							if host.LastError != "" && !host.Connected {
								ui.Text(host.LastError).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
							}
							ui.Row().Style(s.Gap(8)).Children(func() {
								a.mobilePillButton(i18n.T("Reconnect", "重连"), "settings.host.reconnect", false, a.mobileReconnectAll).
									Style(s.Height(30), s.Padding(0, 10))
								a.mobilePillButton(i18n.T("Remove", "移除"), "settings.host.remove", false, func() {
									a.mobileRemoveHost(host.HostID)
								}).Style(s.Height(30), s.Padding(0, 10))
							})
						})
					}
				})
				ui.Row().Style(s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
					a.mobilePillButton(i18n.T("Scan QR Code", "扫码配对"), "settings.scanQR", true, func() {
						a.mobileUI.qrOpen = true
						a.publishUI()
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.TextInput(pairSig).Label("settings.pairField").Placeholder("jijm://pair?...").
						Style(s.Grow(1), s.MinWidth(0), s.Height(36), s.Padding(0, 10), s.Radius(8),
							s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
							s.FontSize(13))
					a.mobilePillButton(i18n.T("Pair", "配对"), "settings.pairSubmit", false, func() {
						a.HandleIncomingPairingURL(a.mobileUI.pairInput)
					})
				})
				ui.Show(sel(a, func() bool { return pairErr.Get() != "" }), func() {
					ui.Text(pairErr).Style(s.FontSize(12.5), s.TextColor(s.Palette.Danger))
				})
			})

			// Appearance.
			a.mobileSettingsSection(i18n.T("Appearance", "外观"), func() {
				a.mobileSegmentedChoice("settings.theme", []mobileChoice{
					{"light", i18n.T("Light", "浅色")},
					{"dark", i18n.T("Dark", "深色")},
					{"system", i18n.T("System", "跟随系统")},
				}, themePref.Get, a.mobileSetTheme)
			})

			// Language.
			a.mobileSettingsSection(i18n.T("Language", "语言"), func() {
				a.mobileSegmentedChoice("settings.lang", []mobileChoice{
					{"zh-CN", "中文"},
					{"en", "English"},
					{"system", i18n.T("System", "跟随系统")},
				}, langPref.Get, a.mobileSetLanguage)
			})

			// Notifications.
			a.mobileSettingsSection(i18n.T("Notifications", "通知"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(jui.IconBell).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
						ui.Text(i18n.T("Local notifications", "本地通知")).Style(s.FontSize(14), s.TextColor(s.Palette.Text))
					})
					ui.Switch(notifSig, "").Label("settings.notifications").OnChange(func() {
						a.mobileSetNotifications(notifSig.Peek())
					})
				})
			})

			// About.
			a.mobileSettingsSection(i18n.T("About", "关于"), func() {
				ui.Text("jijm mobile · Unified MyGo Client").Style(s.FontSize(13), s.TextColor(s.Palette.Text))
				ui.Text(i18n.T("Shared Go core & UI across macOS, iPadOS, and iOS.", "macOS、iPadOS 与 iOS 共享 Go 核心与界面。")).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
			})
		})
	})
}

type mobileChoice struct {
	value string
	label string
}

func (a *App) mobileSettingsSection(title string, build func()) {
	ui.Column().Style(
		s.Width(s.Fill), s.Padding(14), s.Radius(12), s.Gap(10),
		s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
		build()
	})
}

func (a *App) mobileSegmentedChoice(labelPrefix string, choices []mobileChoice, current func() string, pick func(string)) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		for _, ch := range choices {
			entry := ch
			b := ui.ButtonBase().Label(labelPrefix+"."+entry.value).Style(
				s.Grow(1), s.Height(34), s.Radius(8), s.Align(s.Center), s.Justify(s.Center),
				s.Background(func() s.Color {
					if current() == entry.value {
						return s.Palette.Text
					}
					return s.Palette.Background
				}),
				s.BorderWidth(0.5),
				s.BorderColor(func() s.Color {
					if current() == entry.value {
						return s.Transparent
					}
					return s.Palette.Border
				}),
			)
			fg := func() s.Color {
				if current() == entry.value {
					return s.Palette.Background
				}
				return s.Palette.Text
			}
			b.Children(func() {
				ui.Text(entry.label).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(fg))
			})
			b.OnClick(func() { pick(entry.value) })
		}
	})
}
