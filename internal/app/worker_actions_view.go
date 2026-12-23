package app

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// workerSendRow is the card's inline composer. A message belongs to this one
// worker, so it opens under the card's own controls instead of over the
// conversation: Enter sends, Esc puts it away, and hc's refusal stays in the
// row until the next attempt or a cancel.
func (a *App) workerSendRow(errText string, busy bool) {
	s := &a.worker.send
	text := a.bindString(&s.text)
	ui.Column().Style(style.Width(style.Fill), style.Padding(jui.Space4, 0, jui.SpaceTight, 0), style.Gap(jui.Space4)).Children(func() {
		ui.Row().Style(
			style.Width(style.Fill),
			style.Gap(jui.Space4),
			style.Align(style.Center),
			style.Padding(jui.Space4, jui.Space8, jui.Space4, jui.Space4),
			style.Radius(jui.RadiusSM),
			style.Background(style.Palette.Surface),
			style.BorderWidth(0.5),
			style.BorderColor(style.Palette.Border),
		).Children(func() {
			ui.TextArea(text).Lines(1, 5).Placeholder(i18n.T("Message this worker… Enter to send, Esc to cancel", "发送给这个 worker…Enter 发送，Esc 取消")).OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods == 0:
					a.sendWorkerMessage()
					a.publishUI()
					return true
				case k.Key == ui.KeyEscape:
					a.cancelWorkerSend()
					a.publishUI()
					return true
				}
				return false
			}).OnChange(func() {
				a.syncBindings()
				a.publishUI()
			}).Label("worker message").AutoFocus().Style(
				style.Grow(1),
				style.MinWidth(0),
				// One line until the message needs more: the theme's own 80 DIP
				// floor is a paragraph box, not a line under a run card.
				style.MinHeight(20),
				style.Padding(jui.Space4, 0),
				style.BorderWidth(0),
				style.Background(style.Transparent),
				style.FontSize(textSize(textInterface, 0)),
				style.PlaceholderColor(jui.InkTertiaryColor(ui.Current().Theme())),
			)
			jui.IconButton(jui.IconEsc, "cancel worker message", "取消", false, func() {
				a.cancelWorkerSend()
				a.publishUI()
			})
			// The filled circle is the composer's own send: it turns on with
			// the first character, so the field never hints at a disabled
			// button without saying why.
			ui.Dynamic(func() {
				empty := strings.TrimSpace(text.Peek()) == ""
				disabled := busy || empty
				b := ui.ButtonBase().Style(
					style.Width(22), style.Height(22), style.Radius(jui.RadiusMD), style.Align(style.Center), style.Justify(style.Center),
					style.Background(style.Palette.Text), style.Hover(style.Background(style.Palette.AccentHover)),
					style.Disabled(style.Opacity(0.35)),
				).Label("send worker message now").Tooltip("发送").Disabled(disabled)
				b.Children(func() {
					ui.Icon(jui.IconSend).Style(style.FontSize(10), style.TextColor(style.Palette.Background))
				})
				b.OnClick(func() {
					if !disabled {
						a.sendWorkerMessage()
						a.publishUI()
					}
				})
			})
		})
		if errText != "" {
			ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
				ui.Icon(jui.IconAlert).Style(style.FontSize(11), style.TextColor(style.Palette.Danger)).Tooltip(errText)
				ui.Text(errText).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.SingleLine(true)).
					Selectable().Tooltip(errText)
			})
		}
	})
}

// runActionLine is a card's last action outcome: an error stays red until
// another action replaces it, and the full text is the tooltip.
func (a *App) runActionLine(line workerLine) {
	color, ic := style.Palette.TextMuted, jui.IconDot
	if line.isErr {
		color, ic = style.Palette.Danger, jui.IconAlert
	}
	ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
		ui.Icon(ic).Style(style.FontSize(10), style.TextColor(color)).Tooltip(line.text)
		ui.Text(line.text).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(color), style.SingleLine(true)).Tooltip(line.text)
	})
}

// runConfirmRow is the inline confirmation for kill/rm in the shared
// destructive treatment: the warning glyph says which action, the address
// is the data, and a neutral cancel takes the initial focus before the
// filled danger action.
func (a *App) runConfirmRow(r Run) {
	kind := a.worker.confirm.kind
	ic, tip, action := jui.IconPower, "结束 worker 的当前进程", "结束"
	if kind == "rm" {
		ic, tip, action = jui.IconTrash, "移除已结束 worker 的终端记录", "移除"
	}
	ui.Row().Style(style.Width(style.Fill), style.Padding(jui.Space4, 0, 0, 0), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
		ui.Icon(ic).Style(style.FontSize(11), style.TextColor(style.Palette.Warning)).Tooltip(tip)
		ui.Text(r.Terminal).Style(style.FontSize(textSize(textCode, 0)), style.TextColor(style.Palette.TextMuted), style.Font("monospace"), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
		actionButton(actionNeutral, "取消", "cancel worker action", "", false,
			func() {
				a.cancelRunConfirm()
				a.publishUI()
			}).AutoFocus()
		actionButton(actionDanger, action, "confirm worker action", tip, false,
			func() {
				a.confirmRunAction()
				a.publishUI()
			})
	})
}
