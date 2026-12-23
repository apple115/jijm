package app

import (
	"strconv"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/model"
	jui "jijm/internal/ui"
)

func (a *App) chooseComposerPermission(chat *chatState, value string) {
	chat.composer.permissionOpen = false
	chat.composer.restoreFocus = true
	a.setChatPermissionMode(chat, value)
}

// composerPermissionSnapshot is what the permission palette draws.
type composerPermissionSnapshot struct {
	cursor  int
	reveal  bool
	current string
}

// composerPermissionView is the permission chip and its palette. The label is
// the person's choice, not a claim that the SDK applied it: a pending write
// shows a spinner, and pending or error state stays in the tooltip.
func (a *App) composerPermissionView(chat *chatState, box ui.Element) {
	c := ui.Current()
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	label := sel(a, func() string {
		l, _ := a.permissionModeStatus(chat)
		return l
	})
	tip := sel(a, func() string {
		_, t := a.permissionModeStatus(chat)
		return t
	})
	chip := ui.ButtonBase().Key("permission chip").KeepFocus().Label("chat permission").
		Tooltip(tip).Style(style.Padding(0), style.Radius(0), style.Gap(jui.Space4))
	chip.Children(func() {
		ui.Text(func() string { return label.Get() }).Style(style.FontSize(textSize(textInterface, -1.5)), style.TextColor(jui.InkTertiaryColor(t)), style.SingleLine(true))
		ui.Dynamic(func() {
			switch {
			case chat.modePending:
				a.spinner("permission pending", style.Palette.TextMuted)
			case chat.modeError != "":
				ui.Icon(jui.IconAlert).Style(style.FontSize(9), style.TextColor(style.Palette.Danger))
			}
		})
	})
	chip.OnClick(func() {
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
		a.publishUI()
	})
	open := sel(a, func() bool { return chat.composer.permissionOpen })
	ui.Show(open, func() {
		ui.AttachTo(box, composerPalettePlacement, func(panel ui.Element) {
			styleComposerPalette(panel, "permission palette", box, 320, 0)
			panel.OnPressOutside(func() {
				s.permissionOpen, s.restoreFocus = false, true
				a.publishUI()
			})
			panel.OverlayShortcut(0, ui.KeyEscape, func() {
				s.permissionOpen, s.restoreFocus = false, true
				a.publishUI()
			})
			snap := selFunc(a, func() composerPermissionSnapshot {
				return composerPermissionSnapshot{
					cursor:  chat.composer.permissionCursor,
					reveal:  chat.composer.permissionReveal,
					current: permissionModeForChat(chat.meta),
				}
			}, func(x, y composerPermissionSnapshot) bool { return x == y })
			ui.Dynamic(func() {
				v := snap.Get()
				for i, value := range permissionModeChoices {
					rowStyle := []style.Attr{style.Width(style.Fill), style.Padding(jui.Space8, jui.Space12), style.Radius(jui.RadiusSM), style.Gap(jui.Space8)}
					if i == v.cursor {
						rowStyle = append(rowStyle, style.Background(style.Palette.SurfaceHover))
					} else {
						rowStyle = append(rowStyle, style.Hover(style.Background(style.Palette.SurfaceHover)))
					}
					row := ui.ButtonBase().Key("permission " + value).KeepFocus().Style(rowStyle...).
						Label("chat permission " + value).Tooltip(permissionModeDescription(value))
					row.Children(func() {
						// The label alone is jargon; the description under it says
						// what the mode actually changes before it is chosen.
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(jui.SpaceTight)).Children(func() {
							ui.Text(permissionModeName(value)).Style(style.FontSize(textSize(textInterface, 0)))
							ui.Text(permissionModeDescription(value)).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
								TextMuted), style.Width(style.Fill))
						})
						if value == v.current {
							ui.Icon(jui.IconCheck).Style(style.FontSize(11), style.TextColor(style.Palette.Accent)).Label("permission current")
						}
					})
					if i == v.cursor && v.reveal {
						row.ScrollIntoView(ui.ScrollIntoViewOptions{})
					}
					row.OnClick(func() {
						a.chooseComposerPermission(chat, value)
						a.publishUI()
					})
				}
			})
		})
	})
}

// permissionMessage is the in-chat approval card: no modal, no persistent
// rule, one decision for this call.
func (a *App) permissionMessage(item ChatItem) {
	if len(item.Questions) > 0 {
		a.questionMessage(item)
		return
	}

	state := item.PermissionState
	if state == "" {
		state = permissionPending
	}
	border := style.Palette.Warning
	switch state {
	case permissionAllowed:
		border = style.Palette.Success
	case permissionDenied, permissionExpired:
		border = style.Palette.Border
	}
	chat := a.active()
	requester := "Claude"
	if chat != nil {
		if id := chatEngineID(chat.meta); id != model.Claude {
			requester = id.Name()
		}
	}
	ui.Row().Children(func() {
		ui.Column().Style(style.Grow(1), style.MaxWidth(jui.ChatContentWidth), style.Padding(jui.Space12, jui.Space12), style.Radius(jui.RadiusMD), style.Background(style.Palette.
			Surface), style.BorderWidth(0.5), style.BorderColor(border), style.Gap(jui.Space8)).Children(func() {
			ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
				ui.Icon(jui.IconLock).Style(style.FontSize(12), style.TextColor(style.Palette.Warning))
				ui.Text(requester+" 请求权限").Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Text), style.Grow(1), style.SingleLine(true))
				ui.Text(permissionStateName(state)).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
			})
			ui.Text(item.ToolName).Style(style.FontSize(textSize(textCode, 0)), style.Font("monospace"), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
			if item.ToolDetail != "" {
				// The whole input is what gets approved. Six lines fit a real
				// command without turning the card into a wall; the tooltip
				// and selection carry the rest.
				ui.Text(item.ToolDetail).Style(style.FontSize(textSize(textCode, 0)), style.Font("monospace"), style.TextColor(style.Palette.Text), style.MaxLines(6)).Selectable().Label("permission input").Tooltip(item.ToolDetail)
			}
			if item.PermissionNote != "" {
				ui.Text(item.PermissionNote).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true)).Tooltip(item.PermissionNote)
			}
			if item.PermissionError != "" {
				ui.Text(item.PermissionError).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.SingleLine(true))
			}
			if state != permissionPending {
				return
			}
			ui.Row().Style(style.Gap(jui.Space8)).Children(func() {
				allow := ui.ButtonBase().Key("permission allow "+strconv.Itoa(item.PermissionID)).KeepFocus().
					Style(style.Padding(jui.Space4, jui.Space12), style.Radius(jui.RadiusSM), style.Hover(style.Background(style.Palette.SurfaceHover))).
					Label("permission allow").Tooltip("仅允许这一次调用，不创建持久规则")
				allow.Children(func() {
					ui.Text("允许一次").Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Accent))
				})
				allow.OnClick(func() {
					a.decidePermission(chat, item, true)
				})
				deny := ui.ButtonBase().Key("permission deny "+strconv.Itoa(item.PermissionID)).KeepFocus().
					Style(style.Padding(jui.Space4, jui.Space12), style.Radius(jui.RadiusSM), style.Hover(style.Background(style.Palette.SurfaceHover))).
					Label("permission deny").Tooltip("拒绝这次调用，Claude 会收到拒绝原因")
				deny.Children(func() {
					ui.Text("拒绝").Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger))
				})
				deny.OnClick(func() {
					a.decidePermission(chat, item, false)
				})
			})
		})
	})
}
