package app

import (
	"github.com/egoist/mygo/ui"
)

func (a *App) chooseComposerPermission(chat *chatState, value string) {
	chat.composer.permissionOpen = false
	chat.composer.restoreFocus = true
	a.setChatPermissionMode(chat, value)
}

// composerPermissionView is the permission chip and its palette. The label is
// the person's choice, not a claim that the SDK applied it: a pending write
// shows a spinner, and pending or error state stays in the tooltip.
func (a *App) composerPermissionView(c *ui.Context, chat *chatState, box ui.Element) {
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	label, tip := permissionModeStatus(chat)
	chip := ui.ButtonBase(c.Key("permission chip")).KeepFocus().Label("chat permission").
		Tooltip(tip).Padding(5, 7).Radius(6).Gap(5)
	chip.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).SingleLine()
		if chat.modePending {
			a.spinner(c, "permission pending", t.TextMuted)
		} else if chat.modeError != "" {
			ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Danger)
		} else {
			ui.Icon(c, iconDown).FontSize(9).TextColor(t.TextMuted)
		}
	})
	if chip.Hovered() || s.permissionOpen {
		chip.Background(t.SurfaceHover)
	}
	if chip.Clicked() {
		s.permissionOpen = !s.permissionOpen
		s.restoreFocus = true
		if s.permissionOpen {
			s.modelOpen, s.effortOpen = false, false
			s.dismissSlash(a.draft)
			s.permissionCursor, s.permissionReveal = 0, true
			for i, value := range permissionModeChoices {
				if value == permissionModeForChat(chat.meta) {
					s.permissionCursor = i
				}
			}
		}
	}
	if !s.permissionOpen {
		return
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("permission palette")).Label("permission palette").KeepFocus().
			AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0).
			Width(min(320, box.Bounds().W)).Padding(6).Radius(10).Background(t.Background).
			BorderWidth(0.5).BorderColor(t.Border).Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
		panel.Children(func() {
			current := permissionModeForChat(chat.meta)
			for i, value := range permissionModeChoices {
				row := ui.ButtonBase(c.Key("permission "+value)).KeepFocus().FillWidth().Padding(9, 10).Radius(6).
					Label("chat permission " + value).Tooltip(permissionModeDescription(value)).Gap(8)
				if i == s.permissionCursor || row.Hovered() {
					row.Background(t.SurfaceHover)
				}
				row.Children(func() {
					// The label alone is jargon; the description under it says
					// what the mode actually changes before it is chosen.
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, permissionModeName(value)).FontSize(12)
						ui.Text(c, permissionModeDescription(value)).FontSize(12).
							TextColor(t.TextMuted).FillWidth()
					})
					if value == current {
						ui.Icon(c, iconCheck).FontSize(11).TextColor(t.Accent).Label("permission current")
					}
				})
				if i == s.permissionCursor && s.permissionReveal {
					row.ScrollIntoView()
				}
				if row.Clicked() {
					a.chooseComposerPermission(chat, value)
				}
			}
		})
		if panel.OverlayShortcut(0, ui.KeyEscape) || panel.PressedOutside() {
			s.permissionOpen, s.restoreFocus = false, true
		}
	})
}
