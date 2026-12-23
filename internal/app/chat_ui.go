package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func chatToolStateColor(t *ui.Theme, item ChatItem) s.Color {
	if item.ToolDone && !item.ToolOK {
		return t.Danger
	}
	return t.TextMuted
}

func chatParkedEventColor(t *ui.Theme, ev chatParkedEvent) s.Color {
	switch {
	case ev.Failed:
		return t.Danger
	case ev.State == "运行中" || ev.State == "等待":
		return t.Warning
	default:
		return t.TextMuted
	}
}

func (a *App) chatRestartHint(chat *chatState, state remoteChatRestartState, hint string) {
	ui.Row().Style(jui.BannerMotion(), s.Width(s.Fill), s.NoShrink(true), s.Padding(jui.Space4, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		ui.Text(hint).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.MinWidth(0), s.Grow(1))
		if state == remoteChatRestartUnsupported {
			actionButton(actionNeutral, "查看主机", "查看主机", "打开连接设置", false, func() {
				a.openSettings()
				a.settingsForm.section = settingsSectionConnections
				a.settingsForm.hosts.revealHostID = chat.meta.HostID
			}).Style(s.NoShrink(true))
		}
	})
}
