package app

import (
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// remoteReadOnlyBadge is the panels' one read-only mark: a lock and a short
// reason, so a remote tab never looks editable. It is drawn from the target
// host's CanWrite capability, not from a feature probe.
func (a *App) remoteReadOnlyBadge(c *ui.Context, label, reason string) {
	t := c.Theme()
	ui.Row(c).AlignItems(ui.Center).Gap(4).Shrink(0).Height(24).Padding(0, 7).
		Radius(6).BorderWidth(0.5).BorderColor(t.Border).Label(label).Tooltip(reason).
		Children(func() {
			ui.Icon(c, jui.IconLock).FontSize(10).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, "远端只读").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().Shrink(0)
		})
}
