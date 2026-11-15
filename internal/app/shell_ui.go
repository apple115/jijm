package app

import (
	"strconv"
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

// shellEntry draws the composer's shell row for a remote chat only. A local
// chat's shell is the header tabs (chatHeaderTabs), so this row no longer
// exists for it.
func (a *App) shellEntry(c *ui.Context) {
	// The chat column builds this row every frame, so the remote Terminal
	// and Shell projections notice a reconnect, a run change or a closed
	// tab here without a timer.
	a.syncRemoteLivePanels()
	if a.chatIsRemote(a.active()) {
		a.remoteShellEntry(c)
	}
}

// chatHeaderTabs is the chat header's pair of peer tabs: 对话 shows the
// conversation and 本地 shows the local terminal. Exactly one is active, and
// clicking the active tab is a no-op; leaving the terminal is 对话's or the
// bar's ⌄ control's job, never a toggle on 本地.
func (a *App) chatHeaderTabs(c *ui.Context) {
	terminal := a.shellTabOpen()
	ui.Row(c).Label("chat header tabs").Gap(2).Children(func() {
		a.chatHeaderTab(c, "chat tab", "对话", "回到对话", iconChat, !terminal, a.collapseShellTab)
		a.chatHeaderTab(c, "local terminal tab", "本地", "本地终端", iconPrompt, terminal, a.expandShellTab)
	})
}

// chatHeaderTab is one 36 DIP peer tab. Its label carries the active state
// so a test can observe it, because a headless frame has no style query; the
// visible text is the click target. The accent rule sits on the header's own
// 0.5 border.
func (a *App) chatHeaderTab(c *ui.Context, label, text, tip string, ic *ui.SVG, active bool, fn func()) {
	t := c.Theme()
	state := "idle"
	color := t.TextMuted
	if active {
		state = "active"
		color = t.Accent
	}
	b := ui.ButtonBase(c).Label(label+" "+state).Tooltip(tip).
		Height(chatHeaderHeight).Padding(0, 8).Radius(6).Gap(6).AlignItems(ui.Center).
		Children(func() {
			ui.Icon(c, ic).FontSize(12).TextColor(color)
			ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine()
		})
	if active {
		b.BorderWidth(0, 0, 1.5, 0).BorderColor(t.Accent)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && !active {
		fn()
	}
}

// shellTabView is the expanded local terminal: the tab's full-width surface
// below the chat header. A slim bar keeps the target, the connection state
// and restart reachable; the live screen fills the rest and owns the
// keyboard, so Escape and every other key stay the terminal's.
func (a *App) shellTabView(c *ui.Context) {
	// Follow the active chat's shell every frame, as the old entry row did:
	// a project/chat switch parks the previous scope's terminal and
	// restores this scope's own.
	a.syncShellScope()
	t := c.Theme()
	ui.Column(c).Label("local terminal").FillWidth().Grow(1).MinHeight(0).
		Background(t.Background).Children(func() {
		a.shellTabBar(c)
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			a.shellBody(c)
		})
	})
}

// shellTabBar is the terminal's one quiet row: cwd on the left, then the
// 本地 · cols×rows · 已连接 status, restart and collapse on the right.
func (a *App) shellTabBar(c *ui.Context) {
	t := c.Theme()
	host, cwd := a.shellDisplayTarget()
	statusTip := host + ":" + cwd + "\n" + a.shellConnectionStatus()
	ui.Row(c).Height(28).FillWidth().Shrink(0).Gap(6).Padding(0, 12).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconPrompt).FontSize(11).TextColor(t.TextMuted)
		ui.Row(c).Label("local terminal cwd").Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, cwd).Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).
				SingleLine().MinWidth(0).Shrink(1).Tooltip(statusTip)
		})
		a.shellStatusIcon(c, "local terminal connection")
		// A failure to end an old terminal is shown, not silently dropped.
		if msg := a.shellCleanupError(); msg != "" {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Warning).Tooltip(msg)
		}
		ui.Row(c).Label("local terminal status").Shrink(0).Children(func() {
			ui.Text(c, a.shellTabStatus(host)).Font("monospace").FontSize(textSize(textCode, -1.5)).
				TextColor(t.TextMuted).SingleLine().Tooltip("本地终端\n" + statusTip)
		})
		iconButton(c, iconRefresh, "restart shell", "重启到 "+host+":"+cwd, a.stopping, a.restartShell)
		iconButton(c, iconDown, "close shell", "收起终端", false, a.collapseShellTab)
	})
}

// shellTabStatus is the approved quiet line: 本地 · cols×rows · 已连接.
// A shell on another machine names that machine instead of 本地.
func (a *App) shellTabStatus(host string) string {
	if host == "" || host == "local" {
		host = "本地"
	}
	cols, rows := a.shell.cols, a.shell.rows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	return host + " · " + strconv.Itoa(cols) + "×" + strconv.Itoa(rows) + " · " + a.shellConnectionStatus()
}

func (a *App) shellDrawerHeight(c *ui.Context, requested float32) float32 {
	_, h := c.Size()
	limit := max(0, min(h*0.5, h-240))
	if requested <= 0 {
		requested = 240
	}
	return min(max(100, requested), limit)
}

// shellDrawerView is the remote chat's host-shell drawer. A local chat has
// no drawer: its terminal is the header tab, which fills the chat column and
// participates in that layout instead.
func (a *App) shellDrawerView(c *ui.Context) {
	if !a.shell.open {
		return
	}
	if a.chatIsRemote(a.active()) {
		a.remoteShellDrawerView(c)
	}
}
