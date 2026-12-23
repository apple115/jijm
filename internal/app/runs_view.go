package app

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

// runAgeLabel draws the run card's relative age, with the absolute time in
// its tooltip. A run whose terminal reported no creation time draws
// nothing rather than inventing a date.
func runAgeLabel(r Run, now time.Time) {
	age := runAge(r, now)
	if age == "" {
		return
	}
	ui.Text(age).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).
		Label("run age " + r.ID).Tooltip(runAgeTip(r))
}

// runActionButton is a run control as a quiet glyph. The tooltip sits on
// an enabled wrapper, so it stays readable while the button is disabled.
func runActionButton(ic *ui.SVG, label, tip, reason string, disabled bool, fn func()) ui.Element {
	shown := tip
	if disabled && reason != "" {
		shown = tip + "：" + reason
	}
	var row ui.Element
	row = ui.Row().Style(s.Align(s.Center), s.NoShrink(true)).Tooltip(shown).Children(func() {
		b := ui.ButtonBase().Style(s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover)), s.Disabled(s.Opacity(0.35))).Label(label).Disabled(disabled).Children(func() {
			ui.Icon(ic).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
		})
		b.OnClick(func() {
			if !disabled {
				fn()
			}
		})
	})
	return row
}

type runActionView struct {
	ops     bool
	live    bool
	busy    bool
	confirm string
	line    string
	lineErr bool
	hasLine bool
	// send is this card's inline composer being open, and sendErr is hc's
	// refusal inside it: the composer carries its own error so the card line
	// underneath does not repeat it.
	send    bool
	sendErr string
}

// runActionRow draws the run card's person controls: the three frequent
// actions stay visible as icons, and the rest wait in a More menu. Kill
// and remove are the menu's last group, after a separator, and still open
// the existing confirmation row before anything happens. runActions in
// view.go is the call site.
func (a *App) runActionRow(r Run) {
	view := sel(a, func() runActionView {
		line, ok := a.workerLine(r.ID)
		ops := a.workerRPC() != nil
		sendOpen := a.worker.send.runID == r.ID
		sendErr := ""
		if sendOpen {
			sendErr = a.worker.send.err
		}
		return runActionView{
			ops:     ops,
			live:    r.State == "live" && ops,
			busy:    a.workerBusy(r.ID),
			confirm: a.worker.confirm.runID,
			line:    line.text,
			lineErr: line.isErr,
			hasLine: ok,
			send:    sendOpen,
			sendErr: sendErr,
		}
	})
	ui.DynamicOn(view.Get, func(v runActionView) {
		ops, live, busy := v.ops, v.live, v.busy
		reason := ""
		switch {
		case !ops:
			reason = i18n.T("hc not connected", "hc 未连接")
		case busy:
			reason = i18n.T("Previous action still in progress", "上一个操作还在进行")
		case !live:
			reason = i18n.T("Worker not running", "worker 不在运行")
		}

		refreshScreen := func() {
			delete(a.readKeys, r.ID)
			a.readLater(r.Terminal, readLines(r))
			a.publishUI()
		}

		ui.Row().Style(s.Gap(jui.Space4), s.Padding(jui.SpaceTight, 0, 0, 0)).Children(func() {
			runActionButton(jui.IconRefresh, "refresh worker screen", i18n.T("Read screen", "读取屏幕"), reason, !ops, refreshScreen)
			// The same glyph opens and puts the composer away, so a second click
			// never throws away what is being typed.
			sendOpen := v.send
			sendTip := i18n.T("Send message", "发送消息")
			if sendOpen {
				sendTip = i18n.T("Collapse composer", "收起输入框")
			}
			runActionButton(jui.IconSend, "send worker message", sendTip, reason, !live || busy,
				func() {
					if sendOpen {
						a.cancelWorkerSend()
					} else {
						a.openWorkerSend(r)
					}
					a.publishUI()
				})
			runActionButton(jui.IconStop, "interrupt worker", i18n.T("Interrupt current worker task", "中断 worker 当前任务"), reason, !live || busy,
				func() {
					a.interruptRun(r)
					a.publishUI()
				})

			more := ui.ButtonBase().Style(s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("more worker actions").Tooltip(i18n.T("More actions", "更多操作"))
			more.Children(func() {
				ui.Text("…").Style(s.FontSize(textSize(textInterface, 2)), s.TextColor(s.Palette.TextMuted))
			})
			more.Menu(func(m *ui.Menu) {
				m.Style(jui.MenuStyle())
				if cur, ok := a.runByID(r.ID); ok {
					r = cur
					live = cur.State == "live" && ops
					busy = a.workerBusy(r.ID)
				}
				m.Item(i18n.T("Read screen", "读取屏幕")).Disabled(!ops).OnClick(refreshScreen)
				m.Item(i18n.T("Open terminal", "打开终端")).Disabled(!ops).OnClick(func() {
					a.openRunTerminal(r)
					a.publishUI()
				})
				m.Item(i18n.T("Send Enter", "发送 Enter")).Disabled(!live || busy).OnClick(func() {
					a.pressRunKeys(r, "enter")
					a.publishUI()
				})
				m.Item(i18n.T("Send Esc", "发送 Esc")).Disabled(!live || busy).OnClick(func() {
					a.pressRunKeys(r, "esc")
					a.publishUI()
				})
				m.Separator()
				m.Item(i18n.T("Stop worker…", "结束 worker…")).Disabled(!live || busy).OnClick(func() {
					a.requestRunKill(r)
					a.publishUI()
				})
				// A native menu cannot show a tooltip, so the label says why
				// remove is unavailable before the item is chosen.
				rmLabel := i18n.T("Remove worker…", "移除 worker…")
				switch {
				case live:
					rmLabel = i18n.T("Remove worker (stop it first)", "移除 worker（先结束）")
				case !ops:
					rmLabel = i18n.T("Remove worker (hc not connected)", "移除 worker（hc 未连接）")
				}
				m.Item(rmLabel).Disabled(live || !ops || busy).OnClick(func() {
					a.requestRunRm(r)
					a.publishUI()
				})
			})

			if !live {
				ui.Spacer()
				runActionButton(jui.IconTrash, "close worker record", i18n.T("Close and remove terminal record", "关闭并移除终端记录"), reason, !ops || busy,
					func() {
						a.requestRunRm(r)
						a.publishUI()
					})
			}
		})

		if v.send {
			a.workerSendRow(v.sendErr, busy)
		}
		if v.confirm == r.ID {
			a.runConfirmRow(r)
		}
		if v.hasLine && !v.send {
			a.runActionLine(workerLine{text: v.line, isErr: v.lineErr})
		}
	})
}
