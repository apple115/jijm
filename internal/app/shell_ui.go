package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// The drawer describes only the active scope. An idle shell previews the
// target it would start on; every other phase belongs to the shell of that
// same scope, which was restored with its parked terminal on a switch.
func (a *App) shellDisplayTarget() (host, cwd string) {
	on, cwd := a.shell.on, a.shell.cwd
	if a.shell.phase == shellIdle {
		on, cwd = a.shellTarget()
	}
	if on == "" {
		on = "local"
	}
	return on, cwd
}

func (a *App) shellConnectionStatus() string {
	switch a.shell.phase {
	case shellStarting:
		return "连接中"
	case shellLive:
		return "已连接"
	case shellReconnecting:
		return "连接已断开，重连中"
	case shellExited:
		return "已断开，Shell 已退出"
	case shellFailed:
		if a.shell.address != "" {
			return "已断开：" + a.shell.err
		}
		return "连接失败：" + a.shell.err
	default:
		return "未连接"
	}
}

func (a *App) shellStatusIcon(c *ui.Context, key string) {
	t := c.Theme()
	icon, color, size := iconDot, t.TextMuted, float32(6)
	switch a.shell.phase {
	case shellStarting:
		icon, size = iconLoader, 11
	case shellReconnecting:
		icon, color, size = iconLoader, t.Warning, 11
	case shellLive:
		icon, color, size = iconDot, t.Success, 6
	case shellFailed:
		icon, color, size = iconAlert, t.Danger, 11
	}
	el := ui.Icon(c, icon).FontSize(size).TextColor(color).
		Label("shell " + a.shellConnectionStatus()).Tooltip(a.shellConnectionStatus())
	if !c.Preferences().ReduceMotion && (a.shell.phase == shellStarting || a.shell.phase == shellReconnecting) {
		el.Rotate(el.Loop(key, time.Second, ui.Linear) * 360)
	}
}

// shellEntry sits outside the composer surface. It describes only the
// active scope: switching chat/project detaches the previous scope's shell
// and reattaches this scope's, so the machine and cwd here never name
// another project's terminal.
func (a *App) shellEntry(c *ui.Context) {
	// The chat column builds this row every frame, so the remote Terminal
	// and Shell projections notice a reconnect, a run change or a closed
	// tab here without a timer.
	a.syncRemoteLivePanels()
	if a.chatIsRemote(a.active()) {
		a.remoteShellEntry(c)
		return
	}
	a.syncShellScope()
	t := c.Theme()
	host, cwd := a.shellDisplayTarget()
	tip := host + ":" + cwd + "\n" + a.shellConnectionStatus()
	disabled := a.shellClient() == nil && a.shell.phase == shellIdle
	if disabled {
		tip += "\nhc 不可用"
	}
	ui.Row(c).Width(a.chatColumnWidth(c)).
		Margin(4, ui.Auto, 10, ui.Auto).Shrink(0).Children(func() {
		b := ui.ButtonBase(c).Label("open shell").Tooltip(tip).
			Disabled(disabled).Padding(4, 6).Radius(6).MaxWidthPercent(100).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconPrompt).FontSize(13).TextColor(t.TextMuted)
				ui.Text(c, host).FontSize(12).TextColor(t.TextMuted).SingleLine().MinWidth(0).Shrink(1).
					Label("shell entry target " + host).Tooltip(tip)
				a.shellStatusIcon(c, "shell entry connection")
			})
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			if a.shell.open {
				a.hideShellPanel()
			} else {
				a.openShellPanel()
			}
		}
	})
}

func (a *App) shellDrawerHeight(c *ui.Context, requested float32) float32 {
	_, h := c.Size()
	limit := max(0, min(h*0.5, h-240))
	if requested <= 0 {
		requested = 240
	}
	return min(max(100, requested), limit)
}

// The drawer participates in the chat column's layout. Its height can shrink
// further when a multiline draft or attachments need the space above it.
func (a *App) shellDrawerView(c *ui.Context) {
	if !a.shell.open {
		return
	}
	if a.chatIsRemote(a.active()) {
		a.remoteShellDrawerView(c)
		return
	}
	t := c.Theme()
	height := a.shellDrawerHeight(c, a.shell.height)
	panel := ui.Column(c).FillWidth().Height(height).MinHeight(0).Shrink(1).
		Clip().Background(t.Background).Focusable().Label("personal shell drawer")
	// While connecting, focus the container once. A later connection only
	// takes the keyboard if the person has not clicked back into the composer.
	if a.shell.wantFocus && a.shell.phase != shellLive {
		panel.Focus()
		a.shell.wantFocus = false
	}
	if panel.Focused() && a.shell.phase == shellLive {
		a.shell.wantFocus = true
	}
	panel.Children(func() {
		d := ui.Box(c).FillWidth().Height(5).Shrink(0).Label("resize shell drawer").
			Cursor(ui.CursorResizeNS).Tooltip("拖动调整终端高度")
		_, dy, held := d.Dragged()
		if held && dy != 0 {
			a.shell.height = a.shellDrawerHeight(c, height-dy)
			panel.Height(a.shell.height)
		}
		color := t.Border
		if held || d.Hovered() {
			color = t.Accent
		}
		d.Background(color)
		a.shellPanelView(c)
	})
}
