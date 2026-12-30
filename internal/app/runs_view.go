package app

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

func runAgeLabel(r Run, now time.Time) {
	age := runAge(r, now)
	if age == "" {
		return
	}
	ui.Text(age).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).
		Label("run age " + r.ID).Tooltip(runAgeTip(r))
}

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

	send    bool
	sendErr string
}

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
			reason = i18n.T("hc offline", "hc 离线")
		case busy:
			reason = i18n.T("Busy", "忙")
		case !live:
			reason = i18n.T("Not running", "未运行")
		}

		refreshScreen := func() {
			delete(a.readKeys, r.ID)
			a.readLater(r.Terminal, readLines(r))
			a.publishUI()
		}

		ui.Row().Style(s.Gap(jui.Space4), s.Padding(jui.SpaceTight, 0, 0, 0)).Children(func() {
			runActionButton(jui.IconRefresh, "refresh worker screen", i18n.T("Read screen", "读取屏幕"), reason, !ops, refreshScreen)

			sendOpen := v.send
			sendTip := i18n.T("Send", "发送")
			if sendOpen {
				sendTip = i18n.T("Collapse", "收起")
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
			runActionButton(jui.IconStop, "interrupt worker", i18n.T("Interrupt", "中断"), reason, !live || busy,
				func() {
					a.interruptRun(r)
					a.publishUI()
				})

			more := ui.ButtonBase().Style(s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label("more worker actions").Tooltip(i18n.T("More", "更多"))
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

				rmLabel := i18n.T("Remove worker…", "移除 worker…")
				switch {
				case live:
					rmLabel = i18n.T("Remove (stop first)", "移除（先结束）")
				case !ops:
					rmLabel = i18n.T("Remove (offline)", "移除（未连接）")
				}
				m.Item(rmLabel).Disabled(live || !ops || busy).OnClick(func() {
					a.requestRunRm(r)
					a.publishUI()
				})
			})

			if !live {
				ui.Spacer()
				runActionButton(jui.IconTrash, "close worker record", i18n.T("Remove", "移除"), reason, !ops || busy,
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
