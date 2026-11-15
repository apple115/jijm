package app

import "github.com/egoist/mygo/ui"

func (a *App) settingsNotifications(c *ui.Context) {
	t := c.Theme()
	label, tip, problem := a.notificationStatusText()
	ui.Column(c).FillWidth().Gap(16).Label("notification settings").Children(func() {
		a.settingsFormRow(c, "notifications", "系统通知", func() {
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
					iconButton(c, iconSend, "test notification", "发送一条测试系统通知；首次会请求 macOS 授权",
						!a.cfg.notificationsEnabled() || a.notifications.busy, a.testNotification)
					iconButton(c, iconRefresh, "refresh notification status", "重新检查系统通知权限（不会请求授权）",
						a.notifications.busy, a.refreshNotificationStatus)
					iconButton(c, iconGear, "system notification settings", "系统设置 → 通知 → jijm",
						a.notifications.access == notificationUnavailable, a.openNotificationSettings)
				})
			})
			settingsFormHelp(c, "自动通知仅在 jijm 处于后台时发送；启动和重连回放不会提醒。")
		})
	})
}
