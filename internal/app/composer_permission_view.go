package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"

	"jijm/internal/model"
	jui "jijm/internal/ui"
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
		Tooltip(tip).Padding(0).Radius(0).Gap(3)
	chip.Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, -1.5)).TextColor(jui.InkTertiaryColor(t)).SingleLine()
		if chat.modePending {
			a.spinner(c, "permission pending", t.TextMuted)
		} else if chat.modeError != "" {
			ui.Icon(c, jui.IconAlert).FontSize(9).TextColor(t.Danger)
		}
	})
	if chip.Clicked() {
		s.permissionOpen = !s.permissionOpen
		s.restoreFocus = true
		if s.permissionOpen {
			s.modelOpen, s.effortOpen, s.engineOpen = false, false, false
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
						ui.Text(c, permissionModeName(value)).FontSize(textSize(textInterface, 0))
						ui.Text(c, permissionModeDescription(value)).FontSize(textSize(textInterface, 0)).
							TextColor(t.TextMuted).FillWidth()
					})
					if value == current {
						ui.Icon(c, jui.IconCheck).FontSize(11).TextColor(t.Accent).Label("permission current")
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

// permissionMessage is the in-chat approval card: no modal, no persistent
// rule, one decision for this call.
func (a *App) permissionMessage(c *ui.Context, item ChatItem) {
	if len(item.Questions) > 0 {
		a.questionMessage(c, item)
		return
	}
	t := c.Theme()
	state := item.PermissionState
	if state == "" {
		state = permissionPending
	}
	border := t.Warning
	switch state {
	case permissionAllowed:
		border = t.Success
	case permissionDenied, permissionExpired:
		border = t.Border
	}
	chat := a.active()
	requester := "Claude"
	if chat != nil {
		if id := chatEngineID(chat.meta); id != model.Claude {
			requester = id.Name()
		}
	}
	ui.Row(c).Children(func() {
		ui.Column(c).Grow(1).MaxWidth(jui.ChatContentWidth).Padding(10, 12).Radius(10).
			Background(t.Surface).BorderWidth(0.5).BorderColor(border).Gap(6).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconLock).FontSize(12).TextColor(t.Warning)
				ui.Text(c, requester+" 请求权限").FontSize(textSize(textInterface, 0)).TextColor(t.Text).Grow(1).SingleLine()
				ui.Text(c, permissionStateName(state)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			})
			ui.Text(c, item.ToolName).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.TextMuted).SingleLine()
			if item.ToolDetail != "" {
				// The whole input is what gets approved. Six lines fit a real
				// command without turning the card into a wall; the tooltip
				// and selection carry the rest.
				ui.Text(c, item.ToolDetail).FontSize(textSize(textCode, 0)).Font("monospace").TextColor(t.Text).
					MaxLines(6).Selectable().Label("permission input").Tooltip(item.ToolDetail)
			}
			if item.PermissionNote != "" {
				ui.Text(c, item.PermissionNote).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
					SingleLine().Tooltip(item.PermissionNote)
			}
			if item.PermissionError != "" {
				ui.Text(c, item.PermissionError).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine()
			}
			if state != permissionPending {
				return
			}
			ui.Row(c).Gap(6).Children(func() {
				allow := ui.ButtonBase(c.Key("permission allow "+strconv.Itoa(item.PermissionID))).KeepFocus().Padding(5, 10).Radius(6).
					Label("permission allow").Tooltip("仅允许这一次调用，不创建持久规则")
				allow.Children(func() { ui.Text(c, "允许一次").FontSize(textSize(textInterface, 0)).TextColor(t.Accent) })
				if allow.Hovered() {
					allow.Background(t.SurfaceHover)
				}
				if allow.Clicked() {
					a.decidePermission(chat, item, true)
				}
				deny := ui.ButtonBase(c.Key("permission deny "+strconv.Itoa(item.PermissionID))).KeepFocus().Padding(5, 10).Radius(6).
					Label("permission deny").Tooltip("拒绝这次调用，Claude 会收到拒绝原因")
				deny.Children(func() { ui.Text(c, "拒绝").FontSize(textSize(textInterface, 0)).TextColor(t.Danger) })
				if deny.Hovered() {
					deny.Background(t.SurfaceHover)
				}
				if deny.Clicked() {
					a.decidePermission(chat, item, false)
				}
			})
		})
	})
}
