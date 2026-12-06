package app

import (
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// remoteTerminalPanelView is the Terminal tab for a remote chat: a head that
// names the host and run, then the attached terminal or the state its link is
// in. A run's terminal is the tab's only subject; the person's own terminals
// live in the sidebar's 终端 section instead.
func (a *App) remoteTerminalPanelView(c *ui.Context) {
	a.syncRemoteTerminal()
	a.remoteTerminalHead(c)
	a.remoteTerminalBody(c)
}

func (a *App) remoteTerminalHead(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal.remote
	hostName := a.remoteChatHostLabel(a.active())
	ui.Row(c).Label("remote terminal header").Gap(7).Height(jui.InspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, jui.IconMonitor).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, hostName).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(150).
			Label("remote terminal host " + hostName)
		if st.runID != "" {
			terminalChip(c, st.runID)
		}
		a.remoteTerminalStatusGlyph(c)
		ui.Spacer(c)
		jui.IconButton(c, jui.IconRefresh, "retry remote terminal", "重新连接终端", !st.started || st.link == nil,
			a.retryRemoteTerminal)
		jui.IconButton(c, jui.IconEsc, "close terminal", "收起检查器", false, a.toggleGitPanel)
	})
}

func (a *App) remoteTerminalStatusGlyph(c *ui.Context) {
	st := &a.terminal.remote
	theme := c.Theme()
	switch {
	case st.vtErr != "":
		ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(theme.Danger).Tooltip(st.vtErr)
	case st.exitErr != nil:
		ic, color, tip := terminalExitIcon(theme, st.exitErr)
		ui.Icon(c, ic).FontSize(12).TextColor(color).Tooltip(tip)
	case st.started && (st.vt == nil || st.vt.pending):
		a.spinner(c, "remote terminal", theme.TextMuted)
	}
}

// remoteShellState is a remote terminal surface's one disabled state: a
// title, the reason and the icon that names it.
func (a *App) remoteShellState(c *ui.Context, icon *ui.SVG, title, reason string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, icon).FontSize(22).TextColor(t.TextMuted).Label("remote terminal state").Tooltip(reason)
		ui.Text(c, title).FontSize(13).TextColor(t.Text).Tooltip(reason)
		ui.Text(c, reason).FontSize(12).TextColor(t.TextMuted).SingleLine().MaxWidth(360).Tooltip(reason)
	})
}

func (a *App) remoteTerminalBody(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal.remote
	hostName := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	if !health.Online() {
		color := t.Warning
		if health.Connecting() {
			color = t.TextMuted
		}
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Label("remote terminal host status").Children(func() {
			ui.Icon(c, jui.IconTerminal).FontSize(22).TextColor(color)
			ui.Text(c, "此会话在 "+hostName+" 上运行").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(color).Tooltip(health.Tip())
			if health.Err != "" {
				ui.Text(c, health.Err).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
					MaxWidth(320).Tooltip(health.Err)
			}
		})
		return
	}
	if a.hostNeedsUpgrade() {
		// One prompt for the whole tab: an older host is not probed feature by
		// feature and has no text projection to fall back on.
		a.remoteShellState(c, jui.IconTerminal, "host 版本过旧",
			"对方主机的 jijm 版本过旧，升级后才能使用终端")
		return
	}
	if a.remoteTerminalDomainMissing() {
		a.remoteShellState(c, jui.IconTerminal, "该主机未提供终端", "对方主机没有提供终端面板")
		return
	}
	if st.runID == "" {
		// No worker runs in this chat yet; the tab waits for one instead of
		// claiming there is no terminal at all.
		a.remoteShellState(c, jui.IconTerminal, "还没有运行中的 worker",
			"这个会话开始工作后，这里会显示它的终端")
		return
	}
	if st.vtErr != "" {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, st.vtErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().Grow(1).Tooltip(st.vtErr)
			jui.IconButton(c, jui.IconRefresh, "retry remote terminal", "重试", false, a.retryRemoteTerminal)
		})
		return
	}
	if st.vt == nil || st.vt.pending {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			a.spinner(c, "remote terminal", t.TextMuted)
			ui.Text(c, "正在连接终端…").FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1)
		})
		return
	}
	a.remoteTerminalScreen(c)
}

// remoteTerminalScreen draws the run's attached terminal. An ended run keeps
// its last screen, read-only, with the exit state above it.
func (a *App) remoteTerminalScreen(c *ui.Context) {
	st := &a.terminal.remote
	vt := st.vt
	if vt == nil || vt.term == nil {
		return
	}
	a.applyTerminalFont(vt.term, &vt.font)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		if st.exitErr != nil {
			a.remoteTerminalExitBanner(c)
			if st.vt == nil || st.vt.term == nil {
				// The banner's reconnect ran during this build and dropped the
				// old screen; the connecting state is the whole tab now.
				return
			}
			vt = st.vt
		}
		view := vt.term.View(c).Fill()
		switch {
		case st.exitErr != nil:
			// The screen is a record now: it takes no focus and no keys.
			view.IgnoreInput(true)
		case st.vtWantFocus:
			view.Focus()
			st.vtWantFocus = false
		}
	})
	if cols, rows := vt.term.Size(); cols > 0 && rows > 0 {
		st.vtCols, st.vtRows = cols, rows
	}
}

// remoteTerminalExitBanner puts the run's exit visible in the body, where the
// last screen stays readable, with the reconnect a finished run needs before
// typing means anything again.
func (a *App) remoteTerminalExitBanner(c *ui.Context) {
	st := &a.terminal.remote
	theme := c.Theme()
	ic, color, tip := terminalExitIcon(theme, st.exitErr)
	ui.Row(c).Gap(8).Padding(6, 12).FillWidth().Shrink(0).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(theme.Border).Children(func() {
		ui.Icon(c, ic).FontSize(textSize(textInterface, 0)).TextColor(color).Shrink(0)
		ui.Text(c, terminalExitText(st.exitErr)).FontSize(textSize(textInterface, 0)).TextColor(theme.Text).
			SingleLine().Grow(1).MinWidth(0).Tooltip(tip)
		b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("reconnect remote terminal").
			Tooltip("重新连接这个终端").Children(func() {
			ui.Text(c, "重新连接").FontSize(textSize(textInterface, 0)).TextColor(theme.Accent)
		})
		b.BorderWidth(0.5).BorderColor(theme.Border).Shrink(0)
		if b.Hovered() {
			b.Background(theme.SurfaceHover)
		}
		if b.Clicked() {
			a.retryRemoteTerminal()
		}
	})
}
