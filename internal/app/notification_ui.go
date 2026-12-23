package app

import (
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"

	jui "jijm/internal/ui"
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
	sound := a.bindBool(&f.completionSound)
	barkSig := a.bindString(&f.barkInput)
	completionSig := a.bindBool(&f.barkCompletion)
	barkErr := sel(a, func() string { return f.barkErr })
	barkStatus := sel(a, func() string { return f.barkStatus })
	t := ui.Current().Theme()
	ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Label("notification settings").Children(func() {
		a.settingsFormRow("notifications", i18n.T("System notifications", "系统通知"), func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Gap(jui.Space8), s.MinWidth(0), s.Grow(1), s.Align(s.Center)).Children(func() {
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
					}).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(func() s.Color {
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
				settingsRevealActions(func() {
					settingsIconButton(iconSend, "test notification", "Send a test notification; macOS asks for permission the first time",
						false, func() {
							if !a.cfg.notificationsEnabled() || a.notifications.busy {
								return
							}
							a.testNotification()
						}).Disabled(func() bool {
						tick.Get()
						return !a.cfg.notificationsEnabled() || a.notifications.busy
					})
					settingsIconButton(iconRefresh, "refresh notification status", "Check notification permission again (never asks)",
						false, func() {
							if a.notifications.busy {
								return
							}
							a.refreshNotificationStatus()
						}).Disabled(func() bool {
						tick.Get()
						return a.notifications.busy
					})
					settingsIconButton(iconGear, "system notification settings", "System Settings → Notifications → jijm",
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
				ui.Switch(notifSig, "").Label("notifications").Tooltip(i18n.T("Send system notifications", "发送系统通知")).OnChange(func() {
					f.notifications = notifSig.Peek()
					a.applySettingsNotifications()
					a.publishUI()
				})
			})
		})
		if runtime.GOOS == "darwin" {
			a.settingsFormRow("completion sound", i18n.T("Completion sound", "完成音效"), func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("Play when a reply finishes", "对话完成时播放")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)), s.MinWidth(0), s.Grow(1))
					settingsIconButton(iconPlay, "preview completion sound", i18n.T("Preview sound", "试听完成音效"), false, func() { a.playCompletionSound() })
					ui.Switch(sound, "").Label("completion sound switch").OnChange(func() {
						f.completionSound = sound.Peek()
						muted := !f.completionSound
						a.cfg.MuteCompletionSound = muted
						queueSettings(func(s *settingsState) { s.MuteCompletionSound = muted })
						a.publishUI()
					})
				})
			})
		}
		a.settingsFormRow("bark", i18n.T("Phone push", "手机推送"), func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				in := ui.TextInput(barkSig).Placeholder(i18n.T("Paste a Bark URL or key", "粘贴 Bark 链接或密钥"))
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
				in.Label("bark key or url").Style(s.FontSize(textSize(textInterface, -0.5)), s.BorderWidth(0.5), s.BorderColor(t.Border), s.Background(t.Surface), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space12), s.MinWidth(0), s.Grow(1), s.Height(28))
				settingsRevealActions(func() {
					settingsIconButton(iconSend, "test bark notification", "Send a test phone push",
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
			})
			ui.Show(func() bool { tick.Get(); return f.barkErr != "" }, func() {
				settingsFormHelpMemo(barkErr)
			}, func() {
				ui.Show(func() bool { tick.Get(); return f.barkStatus != "" }, func() {
					settingsFormHelpMemo(barkStatus)
				})
			})
		})
		a.settingsFormRow("bark completion", i18n.T("Completion alerts", "完成提醒"), func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
				configured := func() bool {
					tick.Get()
					return a.cfg.Bark != nil && a.cfg.Bark.Configured()
				}
				ui.Text(i18n.T("Push when Chat finishes", "对话结束时推送")).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(settingsTextSecondary(t)), s.MinWidth(0), s.Grow(1))
				ui.Switch(completionSig, "").Label("bark completion").
					Disabled(func() bool {
						return !configured() && strings.TrimSpace(f.barkInput) == ""
					}).OnChange(func() {
					f.barkCompletion = completionSig.Peek()
					a.applySettingsBarkCompletion()
					a.publishUI()
				})
			})
		})
	})
}
