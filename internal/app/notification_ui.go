package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func (a *App) settingsNotifications(c *ui.Context) {
	t := c.Theme()
	f := &a.settingsForm
	label, tip, problem := a.notificationStatusText()
	ui.Column(c).FillWidth().Gap(16).Label("notification settings").Children(func() {
		a.settingsFormRow(c, "notifications", "系统通知", func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Switch(c, &a.settingsForm.notifications).Label("notifications").Changed() {
					a.applySettingsNotifications()
				}
				color, glyph := t.TextMuted, jui.IconCheck
				if problem {
					color, glyph = t.Warning, jui.IconAlert
				} else if a.notifications.busy {
					glyph = jui.IconLoader
				} else if !a.cfg.notificationsEnabled() || a.notifications.access == notificationUnknown {
					glyph = jui.IconHelp
				}
				ui.Row(c).Gap(6).MinWidth(0).Grow(1).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, glyph).FontSize(12).TextColor(color).Shrink(0).Tooltip(tip)
					ui.Text(c, label).FontSize(textSize(textInterface, 1)).TextColor(color).SingleLine().
						MinWidth(0).Grow(1).Label("notification status " + label).Tooltip(tip)
				})
				ui.Row(c).Gap(4).Shrink(0).Children(func() {
					jui.IconButton(c, jui.IconSend, "test notification", "发送一条测试系统通知；首次会请求 macOS 授权",
						!a.cfg.notificationsEnabled() || a.notifications.busy, a.testNotification)
					jui.IconButton(c, jui.IconRefresh, "refresh notification status", "重新检查系统通知权限（不会请求授权）",
						a.notifications.busy, a.refreshNotificationStatus)
					jui.IconButton(c, jui.IconGear, "system notification settings", "系统设置 → 通知 → jijm",
						a.notifications.access == notificationUnavailable, a.openNotificationSettings)
				})
			})
			settingsFormHelp(c, "自动通知仅在 jijm 处于后台时发送；启动和重连回放不会提醒。")
		})
		a.settingsFormRow(c, "bark", "手机推送", func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				in := ui.TextInput(c, &f.barkInput).Label("bark key or url").
					Placeholder("粘贴 Bark 地址或 Key").FontSize(textSize(textInterface, 1)).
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
				jui.IconButton(c, jui.IconSend, "test bark notification", "发送一条测试手机推送",
					f.barkInput == "" || f.barkTesting, a.testBark)
			})
			switch {
			case f.barkErr != "":
				settingsFormHelp(c, f.barkErr)
			case f.barkStatus != "":
				settingsFormHelp(c, f.barkStatus)
			default:
				settingsFormHelp(c, "在 Bark app 首页复制地址，或只填 Key 使用官方服务器 api.day.app。")
			}
		})
		a.settingsFormRow(c, "bark completion", "完成提醒", func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				configured := a.cfg.Bark != nil && a.cfg.Bark.Configured()
				if ui.Switch(c, &f.barkCompletion).Label("bark completion").
					Disabled(!configured && strings.TrimSpace(f.barkInput) == "").Changed() {
					a.applySettingsBarkCompletion()
				}
				ui.Text(c, "Chat 跑完后推送到手机").FontSize(textSize(textInterface, 1)).
					TextColor(t.TextMuted).MinWidth(0).Grow(1)
			})
			settingsFormHelp(c, "只影响完成/失败提醒；bot 主动调用的 notify 不受这个开关影响。")
		})
	})
}
