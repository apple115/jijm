package app

import (
	"github.com/egoist/mygo/ui"
)

func chatToolStateColor(t *ui.Theme, item ChatItem) ui.Color {
	if item.ToolDone && !item.ToolOK {
		return t.Danger
	}
	return t.TextMuted
}

func chatParkedEventColor(t *ui.Theme, ev chatParkedEvent) ui.Color {
	switch {
	case ev.Failed:
		return t.Danger
	case ev.State == "运行中" || ev.State == "等待":
		return t.Warning
	default:
		return t.TextMuted
	}
}

func (a *App) chatRestartHint(c *ui.Context, chat *chatState, state remoteChatRestartState, hint string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Shrink(0).Padding(4, 14).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Text(c, hint).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).MinWidth(0).Grow(1)
		if state == remoteChatRestartUnsupported {
			actionButton(c, actionNeutral, "查看主机", "查看主机", "打开连接设置", false, func() {
				a.openSettings()
				a.settingsForm.section = settingsSectionConnections
				a.settingsForm.hosts.revealHostID = chat.meta.HostID
			}).Shrink(0)
		}
	})
}
