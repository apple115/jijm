package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// notificationStatusGlyph is the status row's glyph and ink: a problem
// outranks the work of checking it.
func notificationStatusGlyph(a *App) (*ui.SVG, s.Color) {
	_, _, problem := a.notificationStatusText()
	color, glyph := s.Palette.TextMuted, iconCheck
	if problem {
		color, glyph = s.Palette.Warning, iconAlert
	} else if a.notifications.busy {
		glyph = iconLoader
	} else if !a.cfg.notificationsEnabled() || a.notifications.access == notificationUnknown {
		glyph = iconHelp
	}
	return glyph, color
}

func (a *App) settingsNotifications() {
	f := &a.settingsForm
	tick := settingsFrameTick()
	notifSig := a.bindBool(&f.notifications)
	barkSig := a.bindString(&f.barkInput)
	completionSig := a.bindBool(&f.barkCompletion)
	barkErr := sel(a, func() string { return f.barkErr })
	barkStatus := sel(a, func() string { return f.barkStatus })
	ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Label("notification settings").Children(func() {
		a.settingsFormRow("notifications", "System notifications", func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Switch(notifSig, "").Label("notifications").Tooltip("发送系统通知").OnChange(func() {
					f.notifications = notifSig.Peek()
					a.applySettingsNotifications()
					a.publishUI()
				})
				ui.Row().Style(s.Gap(6), s.MinWidth(0), s.Grow(1), s.Align(s.Center)).Children(func() {
					ui.Icon(func() *ui.SVG {
						tick.Get()
						glyph, _ := notificationStatusGlyph(a)
						return glyph
					}).Style(s.FontSize(12), s.TextColor(func() s.Color {
						tick.Get()
						_, color := notificationStatusGlyph(a)
						return color
					}), s.NoShrink(true)).Tooltip(func() string {
						tick.Get()
						_, tip, _ := a.notificationStatusText()
						return tip
					})
					ui.Text(func() string {
						tick.Get()
						label, _, _ := a.notificationStatusText()
						return label
					}).Style(s.FontSize(textSize(textInterface, 1)), s.TextColor(func() s.Color {
						tick.Get()
						_, color := notificationStatusGlyph(a)
						return color
					}), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Label(func() string {
						tick.Get()
						label, _, _ := a.notificationStatusText()
						return "notification status " + label
					}).Tooltip(func() string {
						tick.Get()
						_, tip, _ := a.notificationStatusText()
						return tip
					})
				})
				ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
					iconButton(iconSend, "test notification", "Send a test notification; macOS asks for permission the first time",
						false, func() {
							if !a.cfg.notificationsEnabled() || a.notifications.busy {
								return
							}
							a.testNotification()
						}).Disabled(func() bool {
						tick.Get()
						return !a.cfg.notificationsEnabled() || a.notifications.busy
					})
					iconButton(iconRefresh, "refresh notification status", "Check notification permission again (never asks)",
						false, func() {
							if a.notifications.busy {
								return
							}
							a.refreshNotificationStatus()
						}).Disabled(func() bool {
						tick.Get()
						return a.notifications.busy
					})
					iconButton(iconGear, "system notification settings", "System Settings → Notifications → jijm",
						false, func() {
							if a.notifications.access != notificationUnavailable {
								return
							}
							a.openNotificationSettings()
						}).Disabled(func() bool {
						tick.Get()
						return a.notifications.access != notificationUnavailable
					})
				})
			})
			settingsFormHelp("Automatic alerts only fire while jijm is in the background; launches and replays never notify.")
		})
		a.settingsFormRow("bark", "Phone push", func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				in := ui.TextInput(barkSig).Placeholder("Paste a Bark URL or key")
				in.OnChange(func() {
					f.barkInput = barkSig.Peek()
					f.barkErr = ""
					f.barkStatus = ""
					a.publishUI()
				})
				in.OnSubmit(func() {
					f.barkInput = barkSig.Peek()
					a.applySettingsBark()
					a.publishUI()
				})
				in.OnFocus(func(on bool) {
					if !on && f.barkFocused {
						f.barkInput = barkSig.Peek()
						a.applySettingsBark()
					}
					f.barkFocused = on
					a.publishUI()
				})
				in.Label("bark key or url").Style(s.FontSize(textSize(textInterface, 1)), s.BorderWidth(0.5), s.MinWidth(0), s.Grow(1), s.Height(30))
				iconButton(iconSend, "test bark notification", "Send a test phone push",
					false, func() {
						if strings.TrimSpace(f.barkInput) == "" || f.barkTesting {
							return
						}
						a.testBark()
					}).Disabled(func() bool {
					tick.Get()
					return strings.TrimSpace(f.barkInput) == "" || f.barkTesting
				})
			})
			ui.Show(func() bool { tick.Get(); return f.barkErr != "" }, func() {
				settingsFormHelpMemo(barkErr)
			}, func() {
				ui.Show(func() bool { tick.Get(); return f.barkStatus != "" }, func() {
					settingsFormHelpMemo(barkStatus)
				}, func() {
					settingsFormHelp("Paste the address from the Bark app, or a key alone to use api.day.app.")
				})
			})
		})
		a.settingsFormRow("bark completion", "Completion alerts", func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				configured := func() bool {
					tick.Get()
					return a.cfg.Bark != nil && a.cfg.Bark.Configured()
				}
				ui.Switch(completionSig, "").Label("bark completion").
					Disabled(func() bool {
						return !configured() && strings.TrimSpace(f.barkInput) == ""
					}).OnChange(func() {
					f.barkCompletion = completionSig.Peek()
					a.applySettingsBarkCompletion()
					a.publishUI()
				})
				ui.Text("Push when Chat finishes").Style(s.FontSize(textSize(textInterface, 1)), s.TextColor(s.Palette.
					TextMuted), s.MinWidth(0), s.Grow(1))
			})
			settingsFormHelp("Affects completion and failure alerts only; bot notify calls are unaffected.")
		})
	})
}
