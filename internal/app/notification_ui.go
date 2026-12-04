package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

func (a *App) settingsNotifications(c *ui.Context) {
	t := c.Theme()
	f := &a.settingsForm
	label, tip, problem := a.notificationStatusText()
	ui.Column(c).FillWidth().Gap(16).Label("notification settings").Children(func() {
		a.settingsFormRow(c, "notifications", "System notifications", func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Switch(c, &a.settingsForm.notifications).Label("notifications").Changed() {
					a.applySettingsNotifications()
				}
				color, glyph := t.TextMuted, iconCheck
				if problem {
					color, glyph = t.Warning, iconAlert
				} else if a.notifications.busy {
					glyph = iconLoader
				} else if !a.cfg.notificationsEnabled() || a.notifications.access == notificationUnknown {
					glyph = iconHelp
				}
				ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0).Tooltip(tip)
					ui.Text(c, label).FontSize(textSize(textInterface, 1)).TextColor(color).SingleLine().
						MinWidth(0).Grow(1).Label("notification status " + label).Tooltip(tip)
				})
				ui.Row(c).Gap(4).Shrink(0).Children(func() {
					iconButton(c, iconSend, "test notification", "Send a test notification; macOS asks for permission the first time",
						!a.cfg.notificationsEnabled() || a.notifications.busy, a.testNotification)
					iconButton(c, iconRefresh, "refresh notification status", "Check notification permission again (never asks)",
						a.notifications.busy, a.refreshNotificationStatus)
					iconButton(c, iconGear, "system notification settings", "System Settings → Notifications → jijm",
						a.notifications.access == notificationUnavailable, a.openNotificationSettings)
				})
			})
			settingsFormHelp(c, "Automatic alerts only fire while jijm is in the background; launches and replays never notify.")
		})
		a.settingsFormRow(c, "bark", "Phone push", func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				in := ui.TextInput(c, &f.barkInput).Label("bark key or url").
					Placeholder("Paste a Bark URL or key").FontSize(textSize(textInterface, 1)).
					BorderWidth(0.5).MinWidth(0).Grow(1).Height(30)
				if in.Changed() {
					f.barkErr = ""
					f.barkStatus = ""
				}
				switch {
				case in.Submitted():
					a.applySettingsBark()
				case f.barkFocused && !in.Focused():
					a.applySettingsBark()
				}
				f.barkFocused = in.Focused()
				iconButton(c, iconSend, "test bark notification", "Send a test phone push",
					f.barkInput == "" || f.barkTesting, a.testBark)
			})
			switch {
			case f.barkErr != "":
				settingsFormHelp(c, f.barkErr)
			case f.barkStatus != "":
				settingsFormHelp(c, f.barkStatus)
			default:
				settingsFormHelp(c, "Paste the address from the Bark app, or a key alone to use api.day.app.")
			}
		})
		a.settingsFormRow(c, "bark completion", "Completion alerts", func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				configured := a.cfg.Bark != nil && a.cfg.Bark.Configured()
				if ui.Switch(c, &f.barkCompletion).Label("bark completion").
					Disabled(!configured && strings.TrimSpace(f.barkInput) == "").Changed() {
					a.applySettingsBarkCompletion()
				}
				ui.Text(c, "Push when Chat finishes").FontSize(textSize(textInterface, 1)).
					TextColor(t.TextMuted).MinWidth(0).Grow(1)
			})
			settingsFormHelp(c, "Affects completion and failure alerts only; bot notify calls are unaffected.")
		})
	})
}
