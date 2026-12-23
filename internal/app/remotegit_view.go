package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// remoteReadOnlyBadge is the panels' one read-only mark: a lock and a short
// reason, so a remote tab never looks editable. It is drawn from the target
// host's CanWrite capability, not from a feature probe.
func (a *App) remoteReadOnlyBadge(label, reason string) {
	ui.Row().Style(s.Align(s.Center), s.Gap(jui.Space4), s.NoShrink(true), s.Height(24), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border)).Label(label).Tooltip(reason).
		Children(func() {
			ui.Icon(jui.IconLock).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text("远端只读").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
		})
}
