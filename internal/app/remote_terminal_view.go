package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// remoteTerminalPanelView is the Terminal tab for a remote chat: a head that
// names the host and run, then the attached terminal or the state its link is
// in. A run's terminal is the tab's only subject; the person's own terminals
// live in the sidebar's 终端 section instead.
func (a *App) remoteTerminalPanelView() {
	a.uiPublishWhile(func() bool { return true })
	a.syncRemoteTerminal()
	a.remoteTerminalHead()
	a.remoteTerminalBody()
}

func (a *App) remoteTerminalHead() {
	hostName := a.remoteChatHostLabel(a.active())
	runID := sel(a, func() string { return a.terminal.remote.runID })
	retryDisabled := sel(a, func() bool {
		st := &a.terminal.remote
		return !st.started || st.link == nil
	})
	ui.Row().Label("remote terminal header").Style(s.Gap(7), s.Height(jui.InspectorHeaderHeight), s.Padding(0, 14), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		ui.Icon(jui.IconMonitor).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Text(hostName).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(150)).
			Label("remote terminal host " + hostName)
		ui.DynamicOn(runID.Get, func(runID string) {
			if runID != "" {
				terminalChip(runID)
			}
		})
		a.remoteTerminalStatusGlyph()
		ui.Spacer()
		ui.DynamicOn(retryDisabled.Get, func(disabled bool) {
			jui.IconButton(jui.IconRefresh, "retry remote terminal", "重新连接终端", disabled,
				a.retryRemoteTerminal)
		})
		jui.IconButton(jui.IconEsc, "close terminal", "收起检查器", false, a.toggleGitPanel)
	})
}

func (a *App) remoteTerminalStatusGlyph() {
	c := ui.Current()
	theme := c.Theme()
	kind := sel(a, func() int {
		st := &a.terminal.remote
		switch {
		case st.vtErr != "":
			return 1
		case st.exitErr != nil:
			return 2
		case st.started && (st.vt == nil || st.vt.pending):
			return 3
		}
		return 0
	})
	ui.DynamicOn(kind.Get, func(kind int) {
		st := &a.terminal.remote
		switch kind {
		case 1:
			ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger)).Tooltip(st.vtErr)
		case 2:
			ic, color, tip := terminalExitIcon(theme, st.exitErr)
			ui.Icon(ic).Style(s.FontSize(12), s.TextColor(color)).Tooltip(tip)
		case 3:
			a.spinner("remote terminal", s.Palette.TextMuted)
		}
	})
}

// remoteShellState is a remote terminal surface's one disabled state: a
// title, the reason and the icon that names it.
func (a *App) remoteShellState(icon *ui.SVG, title, reason string) {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(0, 24)).Children(func() {
		ui.Icon(icon).Style(s.FontSize(22), s.TextColor(s.Palette.TextMuted)).Label("remote terminal state").Tooltip(reason)
		ui.Text(title).Style(s.FontSize(13), s.TextColor(s.Palette.Text)).Tooltip(reason)
		ui.Text(reason).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(360)).Tooltip(reason)
	})
}

// remoteTerminalBodyKey is what the tab's body shows: the state branch and
// the text that explains it, so the branch is remade when either changes.
type remoteTerminalBodyKey struct {
	kind int
	text string
}

func (a *App) remoteTerminalBodyKey() remoteTerminalBodyKey {
	health := a.remoteChatHealth()
	st := &a.terminal.remote
	switch {
	case !health.Online():
		text := health.Word()
		if health.Tip() != "" {
			text += "\x1f" + health.Tip()
		}
		if health.Err != "" {
			text += "\x1f" + health.Err
		}
		if health.Connecting() {
			text += "\x1fconnecting"
		}
		return remoteTerminalBodyKey{kind: 1, text: text}
	case a.hostNeedsUpgrade():
		return remoteTerminalBodyKey{kind: 2}
	case a.remoteTerminalDomainMissing():
		return remoteTerminalBodyKey{kind: 3}
	case st.runID == "":
		return remoteTerminalBodyKey{kind: 4}
	case st.vtErr != "":
		return remoteTerminalBodyKey{kind: 5, text: st.vtErr}
	case st.vt == nil || st.vt.pending:
		return remoteTerminalBodyKey{kind: 6}
	}
	return remoteTerminalBodyKey{}
}

func (a *App) remoteTerminalBody() {
	hostName := a.remoteChatHostLabel(a.active())
	body := sel(a, func() remoteTerminalBodyKey { return a.remoteTerminalBodyKey() })
	ui.DynamicOn(body.Get, func(body remoteTerminalBodyKey) {
		st := &a.terminal.remote
		switch body.kind {
		case 1:
			health := a.remoteChatHealth()
			color := s.Palette.Warning
			if health.Connecting() {
				color = s.Palette.TextMuted
			}
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.Padding(0, 24)).Label("remote terminal host status").Children(func() {
				ui.Icon(jui.IconTerminal).Style(s.FontSize(22), s.TextColor(color))
				ui.Text("此会话在 "+hostName+" 上运行").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				ui.Text(health.Word()).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(color)).Tooltip(health.Tip())
				if health.Err != "" {
					ui.Text(health.Err).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(320)).Tooltip(health.Err)
				}
			})
		case 2:
			// One prompt for the whole tab: an older host is not probed feature by
			// feature and has no text projection to fall back on.
			a.remoteShellState(jui.IconTerminal, "host 版本过旧",
				"对方主机的 jijm 版本过旧，升级后才能使用终端")
		case 3:
			a.remoteShellState(jui.IconTerminal, "该主机未提供终端", "对方主机没有提供终端面板")
		case 4:
			// No worker runs in this chat yet; the tab waits for one instead of
			// claiming there is no terminal at all.
			a.remoteShellState(jui.IconTerminal, "还没有运行中的 worker",
				"这个会话开始工作后，这里会显示它的终端")
		case 5:
			ui.Row().Style(s.Gap(6), s.Padding(8, 12), s.Align(s.Center)).Children(func() {
				ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
				ui.Text(st.vtErr).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.Grow(1)).Tooltip(st.vtErr)
				jui.IconButton(jui.IconRefresh, "retry remote terminal", "重试", false, a.retryRemoteTerminal)
			})
		case 6:
			ui.Row().Style(s.Gap(6), s.Padding(8, 12), s.Align(s.Center)).Children(func() {
				a.spinner("remote terminal", s.Palette.TextMuted)
				ui.Text("正在连接终端…").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1))
			})
		default:
			a.remoteTerminalScreen()
		}
	})
}

// remoteTerminalScreenKey remakes the attached screen when its exit state or
// its attachment changes.
type remoteTerminalScreenKey struct {
	vt   *remoteShellVT
	exit bool
}

// remoteTerminalScreen draws the run's attached terminal. An ended run keeps
// its last screen, read-only, with the exit state above it.
func (a *App) remoteTerminalScreen() {
	st := &a.terminal.remote
	vt := st.vt
	if vt == nil || vt.term == nil {
		return
	}
	a.applyTerminalFont(vt.term, &vt.font)
	screen := sel(a, func() remoteTerminalScreenKey {
		st := &a.terminal.remote
		return remoteTerminalScreenKey{vt: st.vt, exit: st.exitErr != nil}
	})
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		ui.DynamicOn(screen.Get, func(screen remoteTerminalScreenKey) {
			st := &a.terminal.remote
			if screen.exit {
				a.remoteTerminalExitBanner()
				if st.vt == nil || st.vt.term == nil {
					// The banner's reconnect ran during this build and dropped the
					// old screen; the connecting state is the whole tab now.
					return
				}
			}
			vt := screen.vt
			if vt == nil || vt.term == nil {
				return
			}
			view := vt.term.View().Style(s.Width(s.Fill), s.Height(s.Fill))
			switch {
			case screen.exit:
				// The screen is a record now: it takes no focus and no keys.
				view.IgnoreInput(true)
			case st.vtWantFocus:
				view.AutoFocus()
			}
		})
	})
	if cols, rows := vt.term.Size(); cols > 0 && rows > 0 {
		st.vtCols, st.vtRows = cols, rows
	}
}

// remoteTerminalExitBanner puts the run's exit visible in the body, where the
// last screen stays readable, with the reconnect a finished run needs before
// typing means anything again.
func (a *App) remoteTerminalExitBanner() {
	c := ui.Current()
	st := &a.terminal.remote
	theme := c.Theme()
	ic, color, tip := terminalExitIcon(theme, st.exitErr)
	ui.Row().Style(s.Gap(8), s.Padding(6, 12), s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).Children(func() {
		ui.Icon(ic).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(color), s.NoShrink(true))
		ui.Text(terminalExitText(st.exitErr)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(tip)
		b := ui.ButtonBase().Style(s.Padding(3, 8), s.Radius(6), s.NoShrink(true), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			s.Hover(s.Background(s.Palette.SurfaceHover))).Label("reconnect remote terminal").
			Tooltip("重新连接这个终端").Children(func() {
			ui.Text("重新连接").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Accent))
		})
		b.OnClick(func() {
			a.retryRemoteTerminal()
			a.publishUI()
		})
	})
}
