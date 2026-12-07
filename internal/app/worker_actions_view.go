package app

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// workerSendView is the send-message popup: the run's identity, an error
// line when hc refused, and a TextArea. Enter sends; Esc cancels.
func (a *App) workerSendView() {
	s := &a.worker.send
	open := a.bindBool(&s.open)
	hasErr := sel(a, func() bool { return a.worker.send.err != "" })
	errText := sel(a, func() string { return a.worker.send.err })
	busy := sel(a, func() bool { return a.worker.send.busy })
	text := a.bindString(&s.text)
	ui.Dialog(open, func(panel ui.Element) {
		dialogBody(dialogWidthForm, func() {
			ui.Icon(jui.IconSend).Style(style.FontSize(18), style.TextColor(style.Palette.Accent)).Label("send worker message")
			ui.Text(s.name).Style(style.FontSize(textSize(textInterface, 1)), style.FontWeight(style.Bold), style.SingleLine(true))
			ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(jui.IconTerminal).Style(style.FontSize(10), style.TextColor(style.Palette.TextMuted))
				ui.Text(s.terminal).Style(style.FontSize(textSize(textCode, 0)), style.TextColor(style.Palette.TextMuted), style.Font("monospace"), style.SingleLine(true))
			})
			ui.Show(hasErr, func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Icon(jui.IconAlert).Style(style.FontSize(11), style.TextColor(style.Palette.Danger)).Tooltip(errText)
					ui.Text(errText).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger)).
						Selectable().Tooltip(errText)
				})
			})
			ui.TextArea(text).Lines(2, 6).OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods == 0:
					if !busy.Peek() {
						a.sendWorkerMessage()
						a.publishUI()
					}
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
			}).Label("worker message").AutoFocus().Style(style.Grow(1))
			ui.Dynamic(func() {
				ui.Row().Style(style.Gap(6), style.Justify(style.End)).Children(func() {
					jui.IconButton(jui.IconEsc, "cancel worker message", "取消", false, func() {
						a.cancelWorkerSend()
						a.publishUI()
					})
					jui.IconButton(jui.IconSend, "send worker message now", "发送",
						busy.Peek() || strings.TrimSpace(text.Peek()) == "", func() {
							a.sendWorkerMessage()
							a.publishUI()
						})
				})
			})
		})
	})
	ui.Watch(open.Get, func(isOpen, wasOpen bool) {
		if isOpen || !wasOpen {
			return
		}
		// The popup may be dismissed by its backdrop or Escape before the
		// popup's own buttons see the click; clear the leftover state.
		s.runID = ""
		s.terminal = ""
		s.name = ""
		s.text = ""
		s.err = ""
		s.busy = false
	})
}

// runActionLine is a card's last action outcome: an error stays red until
// another action replaces it, and the full text is the tooltip.
func (a *App) runActionLine(line workerLine) {
	color, ic := style.Palette.TextMuted, jui.IconDot
	if line.isErr {
		color, ic = style.Palette.Danger, jui.IconAlert
	}
	ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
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
	ui.Row().Style(style.Width(style.Fill), style.Padding(4, 0, 0, 0), style.Gap(6), style.Align(style.Center)).Children(func() {
		ui.Icon(ic).Style(style.FontSize(11), style.TextColor(style.Palette.Warning)).Tooltip(tip)
		ui.Text(r.Terminal).Style(style.FontSize(textSize(textCode, 0)), style.TextColor(style.Palette.TextMuted), style.Font("monospace"), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
		actionButton(actionNeutral, "取消", "cancel worker action", "保留 worker", false,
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
