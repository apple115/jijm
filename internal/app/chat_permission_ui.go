package app

import (
	"github.com/egoist/mygo/ui"
)

// permissionModeLabels is the selector's options, kept in
// permissionModeChoices order.
func permissionModeLabels() []string {
	labels := make([]string, 0, len(permissionModeChoices))
	for _, choice := range permissionModeChoices {
		labels = append(labels, permissionModeName(choice))
	}
	return labels
}

// chatPermissionControl is the header's permission mode picker. The selected
// label is the person's choice, not a claim that the SDK applied it: a
// pending write shows a spinner, and pending or error state stays in the
// tooltip.
func (a *App) chatPermissionControl(c *ui.Context, chat *chatState) {
	t := c.Theme()
	label, tip := permissionModeStatus(chat)
	ui.Icon(c, iconLock).FontSize(12).Shrink(0).TextColor(t.TextMuted).Tooltip(tip)
	selected := label
	if ui.Select(c, &selected, permissionModeLabels()).Label("permission mode").Tooltip(tip).
		FontSize(12).MaxWidth(96).Shrink(0).Changed() {
		if value, ok := permissionModeValue(selected); ok {
			a.setChatPermissionMode(chat, value)
		}
	}
	if chat.modePending {
		a.spinner(c, "permission mode pending", t.TextMuted)
	}
}
