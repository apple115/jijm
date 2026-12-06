package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// workerSendView is the send-message popup: the run's identity, an error
// line when hc refused, and a TextArea. Enter sends; Esc cancels.
func (a *App) workerSendView(c *ui.Context) {
	s := &a.worker.send
	if !s.open {
		return
	}
	ui.Modal(c, &s.open, func() {
		dialogBody(c, dialogWidthForm, func() {
			t := c.Theme()
			ui.Icon(c, jui.IconSend).FontSize(18).TextColor(t.Accent).Label("send worker message")
			ui.Text(c, s.name).FontSize(textSize(textInterface, 1)).Bold().SingleLine()
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconTerminal).FontSize(10).TextColor(t.TextMuted)
				ui.Text(c, s.terminal).FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
					Font("monospace").SingleLine()
			})
			if s.err != "" {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, jui.IconAlert).FontSize(11).TextColor(t.Danger).Tooltip(s.err)
					ui.Text(c, s.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
						Selectable().Tooltip(s.err)
				})
			}
			in := ui.TextArea(c, &s.text).Lines(2, 6).Grow(1).
				Label("worker message").AutoFocus()
			in.OnTextKey(func(k ui.TextKey) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods == 0:
					if !s.busy {
						a.sendWorkerMessage()
					}
					return true
				case k.Key == ui.KeyEscape:
					a.cancelWorkerSend()
					return true
				}
				return false
			})
			ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
				jui.IconButton(c, jui.IconEsc, "cancel worker message", "取消", false,
					a.cancelWorkerSend)
				jui.IconButton(c, jui.IconSend, "send worker message now", "发送",
					s.busy || strings.TrimSpace(s.text) == "", a.sendWorkerMessage)
			})
		})
	})
	if !s.open {
		// The popup may be dismissed by its backdrop or Escape before the
		// popup's own buttons see the click; clear the leftover state.
		s.runID = ""
		s.terminal = ""
		s.name = ""
		s.text = ""
		s.err = ""
		s.busy = false
	}
}

// runActionLine is a card's last action outcome: an error stays red until
// another action replaces it, and the full text is the tooltip.
func (a *App) runActionLine(c *ui.Context, line workerLine) {
	t := c.Theme()
	color, ic := t.TextMuted, jui.IconDot
	if line.isErr {
		color, ic = t.Danger, jui.IconAlert
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, ic).FontSize(10).TextColor(color).Tooltip(line.text)
		ui.Text(c, line.text).FontSize(textSize(textInterface, 0)).TextColor(color).
			SingleLine().Tooltip(line.text)
	})
}

// runConfirmRow is the inline confirmation for kill/rm in the shared
// destructive treatment: the warning glyph says which action, the address
// is the data, and a neutral cancel takes the initial focus before the
// filled danger action.
func (a *App) runConfirmRow(c *ui.Context, r Run) {
	t := c.Theme()
	kind := a.worker.confirm.kind
	ic, tip, action := jui.IconPower, "结束 worker 的当前进程", "结束"
	if kind == "rm" {
		ic, tip, action = jui.IconTrash, "移除已结束 worker 的终端记录", "移除"
	}
	ui.Row(c).FillWidth().Padding(4, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, ic).FontSize(11).TextColor(t.Warning).Tooltip(tip)
		ui.Text(c, r.Terminal).FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
			Font("monospace").SingleLine().Grow(1).MinWidth(0)
		actionButton(c, actionNeutral, "取消", "cancel worker action", "保留 worker", false,
			a.cancelRunConfirm).AutoFocus()
		actionButton(c, actionDanger, action, "confirm worker action", tip, false,
			a.confirmRunAction)
	})
}
