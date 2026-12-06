package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// runAgeLabel draws the run card's relative age, with the absolute time in
// its tooltip. A run whose terminal reported no creation time draws
// nothing rather than inventing a date.
func runAgeLabel(c *ui.Context, r Run, now time.Time) {
	age := runAge(r, now)
	if age == "" {
		return
	}
	ui.Text(c, age).FontSize(textSize(textInterface, -1)).TextColor(c.Theme().TextMuted).Shrink(0).
		Label("run age " + r.ID).Tooltip(runAgeTip(r))
}

// runActionButton is a run control as a quiet glyph. The tooltip sits on
// an enabled wrapper, so it stays readable while the button is disabled.
func runActionButton(c *ui.Context, ic *ui.SVG, label, tip, reason string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	shown := tip
	if disabled && reason != "" {
		shown = tip + "：" + reason
	}
	var row ui.Element
	row = ui.Row(c).AlignItems(ui.Center).Shrink(0).Tooltip(shown).Children(func() {
		b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Children(func() {
			ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
		})
		if disabled {
			b.Disabled(true).Opacity(0.35)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !disabled {
			fn()
		}
	})
	return row
}

// runActionRow draws the run card's person controls: the three frequent
// actions stay visible as icons, and the rest wait in a More menu. Kill
// and remove are the menu's last group, after a separator, and still open
// the existing confirmation row before anything happens. runActions in
// view.go is the call site.
func (a *App) runActionRow(c *ui.Context, r Run) {
	t := c.Theme()
	ops := a.workerRPC()
	live := r.State == "live" && ops != nil
	busy := a.workerBusy(r.ID)

	reason := ""
	switch {
	case ops == nil:
		reason = "hc 未连接"
	case busy:
		reason = "上一个操作还在进行"
	case !live:
		reason = "worker 不在运行"
	}

	ui.Row(c).Gap(4).Padding(2, 0, 0, 0).Children(func() {
		runActionButton(c, jui.IconRefresh, "refresh worker screen", "读取屏幕", reason, ops == nil, func() {
			delete(a.readKeys, r.ID)
			a.readLater(r.Terminal, readLines(r))
		})
		runActionButton(c, jui.IconSend, "send worker message", "发送消息", reason, !live || busy,
			func() { a.openWorkerSend(r) })
		runActionButton(c, jui.IconStop, "interrupt worker", "中断 worker 当前任务", reason, !live || busy,
			func() { a.interruptRun(r) })

		more := ui.ButtonBase(c).Padding(5).Radius(6).
			Label("more worker actions").Tooltip("更多操作")
		more.Children(func() {
			ui.Text(c, "…").FontSize(textSize(textInterface, 2)).TextColor(t.TextMuted)
		})
		if more.Hovered() {
			more.Background(t.SurfaceHover)
		}
		more.Menu(func(m *ui.Menu) {
			if m.Item("读取屏幕").Disabled(ops == nil).Chosen() {
				delete(a.readKeys, r.ID)
				a.readLater(r.Terminal, readLines(r))
			}
			if m.Item("打开终端").Disabled(ops == nil).Chosen() {
				a.openRunTerminal(r)
			}
			if m.Item("发送 Enter").Disabled(!live || busy).Chosen() {
				a.pressRunKeys(r, "enter")
			}
			if m.Item("发送 Esc").Disabled(!live || busy).Chosen() {
				a.pressRunKeys(r, "esc")
			}
			m.Separator()
			if m.Item("结束 worker…").Disabled(!live || busy).Chosen() {
				a.requestRunKill(r)
			}
			// A native menu cannot show a tooltip, so the label says why
			// remove is unavailable before the item is chosen.
			rmLabel := "移除 worker…"
			switch {
			case live:
				rmLabel = "移除 worker（先结束）"
			case ops == nil:
				rmLabel = "移除 worker（hc 未连接）"
			}
			if m.Item(rmLabel).Disabled(live || ops == nil || busy).Chosen() {
				a.requestRunRm(r)
			}
		})

		if !live {
			ui.Spacer(c)
			runActionButton(c, jui.IconTrash, "close worker record", "关闭并移除终端记录", reason, ops == nil || busy,
				func() { a.requestRunRm(r) })
		}
	})

	if a.worker.confirm.runID == r.ID {
		a.runConfirmRow(c, r)
	}
	if line, ok := a.workerLine(r.ID); ok {
		a.runActionLine(c, line)
	}
}
