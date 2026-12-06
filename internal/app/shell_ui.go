package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// The terminal page is the selected terminal's whole surface: one 42 DIP
// header (name · machine · state, then restart and close), and below it the
// live screen at the full width of the chat column. It replaces the
// conversation the way the bot page does; choosing a chat or a bot returns to
// that page and the terminal keeps running in hc.

// shellDisplayTarget is the machine and directory a page or a phone names for
// the personal terminal: the selected one, or what a new terminal would open.
func (a *App) shellDisplayTarget() (host, cwd string) {
	if item := a.terminals.selected; item != nil {
		host, cwd = item.host, item.cwd
		if item.jijmHost != "" {
			// A paired host is named by its pairing record; its directories
			// mean nothing here, so the cwd stays empty.
			host = item.hostName
		}
	} else {
		host, cwd = a.terminalDefaultTarget()
	}
	if host == "" {
		host = "local"
	}
	return host, cwd
}

// shellConnectionStatus is the one line a phone and the page header read for
// the selected terminal.
func (a *App) shellConnectionStatus() string {
	item := a.terminals.selected
	if item == nil {
		return "未连接"
	}
	return terminalStatusText(item)
}

// terminalPageView draws the selected terminal: its header and its screen.
func (a *App) terminalPageView(c *ui.Context) {
	item := a.terminals.selected
	if item == nil {
		return
	}
	t := c.Theme()
	ui.Column(c).Label("terminal page").FillWidth().FillHeight().Clip().Children(func() {
		a.terminalPageHeader(c, item)
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Background(t.Background).Children(func() {
			a.terminalBody(c, item)
		})
	})
}

// terminalPageHeader is the page's one quiet row: the name, its machine and
// state, then restart and close. It drags the window like the chat header so
// the top band still works.
func (a *App) terminalPageHeader(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	status := terminalStatusText(item)
	tip := item.name + "\n" + item.machineLabel()
	if item.cwd != "" {
		tip += "\n" + item.cwd
	}
	tip += "\n" + status
	ui.Row(c).Label("terminal page header").Height(jui.ChatHeaderHeight).Shrink(0).FillWidth().
		Gap(8).Padding(0, 14).AlignItems(ui.Center).Background(t.Background).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).DragWindow().Children(func() {
		ui.Icon(c, jui.IconPrompt).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, item.name).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).
			SingleLine().Shrink(1).MaxWidth(220).Tooltip(tip).Label("terminal page name " + item.name)
		jui.Hairline(c, t.Border, true).Height(14).Width(1).Margin(0, 2).Label("terminal title divider")
		ui.Text(c, item.machineLabel()).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().Shrink(0).Tooltip(tip)
		a.terminalStatusMark(c, item)
		ui.Spacer(c)
		if msg := a.shellCleanupError(); msg != "" {
			ui.Icon(c, jui.IconAlert).FontSize(11).TextColor(t.Warning).Tooltip(msg)
		}
		terminalHeaderIcon(c, jui.IconRefresh, "restart terminal", "重启终端", a.stopping || a.hcReconnecting,
			func() { a.restartShell(item) })
		closeTip := "关闭终端（结束进程）"
		if item.jijmHost != "" {
			// The program runs on the paired host, which keeps it: this ends
			// only the view.
			closeTip = "关闭这个终端视图（host 上的终端继续运行）"
		}
		terminalHeaderIcon(c, jui.IconTrash, "close terminal", closeTip, a.stopping,
			func() { a.closeShell(item) })
	})
}

func terminalHeaderIcon(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Size(24, 24).Radius(5).Center().Label(label).Tooltip(tip).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(t.TextMuted)
	})
	if b.Hovered() && !disabled {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && !disabled {
		fn()
	}
}

// terminalStatusMark is the header's state dot and word, in the list's own
// status colours.
func (a *App) terminalStatusMark(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	text := terminalStatusText(item)
	icon, color, size := jui.IconDot, t.TextMuted, float32(6)
	switch item.phase {
	case shellStarting:
		icon, size = jui.IconLoader, 11
	case shellReconnecting:
		icon, color, size = jui.IconLoader, t.Warning, 11
	case shellLive:
		icon, color, size = jui.IconDot, t.Success, 6
	case shellExited:
		icon, color = jui.IconDot, t.TextMuted
	case shellFailed:
		icon, color, size = jui.IconAlert, t.Danger, 11
	}
	el := ui.Icon(c, icon).FontSize(size).TextColor(color).
		Label("terminal status " + terminalPhaseWord(item.phase)).Tooltip(text)
	if !c.Preferences().ReduceMotion && (item.phase == shellStarting || item.phase == shellReconnecting) {
		el.Rotate(el.Loop("terminal status "+item.name, time.Second, ui.Linear) * 360)
	}
	ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine().
		Shrink(1).MaxWidth(260).Tooltip(text)
}

// terminalBody is the selected terminal's live surface: the emulator when it
// runs, and the state that explains a start, a failure or an exit otherwise.
func (a *App) terminalBody(c *ui.Context, item *terminalItem) {
	switch item.phase {
	case shellStarting:
		a.terminalLoadingState(c)
	case shellFailed:
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			a.terminalScreenView(c, item, false)
			a.terminalFailedState(c, item)
		})
	case shellLive:
		a.terminalScreenView(c, item, true)
	case shellReconnecting:
		// Keep the last screen: it is still the person's output. The header
		// spinner is the state, and no keys are claimed while the stream is
		// down, so typing cannot look as if it reached the shell.
		a.terminalScreenView(c, item, false)
	case shellExited:
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			a.terminalScreenView(c, item, false)
			a.terminalExitState(c, item)
		})
	default:
		a.terminalEmptyState(c, item)
	}
}

// terminalScreenView draws the emulator with the terminal theme every other
// terminal surface uses.
func (a *App) terminalScreenView(c *ui.Context, item *terminalItem, focus bool) {
	if item.screen == nil {
		return
	}
	a.applyTerminalFont(item.screen, &a.shell.font)
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		view := item.screen.View(c).Fill()
		if item.observe {
			view.IgnoreInput(true)
			return
		}
		if focus {
			// Opening the page explicitly takes focus even if the view's
			// identity survived; spend the request once so later clicks keep
			// focus where the person put it.
			if a.shell.wantFocus {
				view.Focus()
				a.shell.wantFocus = false
			}
		}
	})
	// The view laid the terminal out in the last frame; keep that size for
	// the next start.
	if item.observe {
		return
	}
	if cols, rows := item.screen.Size(); cols > 0 && rows > 0 {
		a.shell.cols, a.shell.rows = cols, rows
	}
}

func (a *App) terminalExitState(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	text, ok := shellExitSummary(item.exitErr)
	color := t.Danger
	ic := jui.IconAlert
	if ok {
		color, ic = t.Success, jui.IconCheck
	}
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Shrink(0).
		BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		ui.Text(c, text).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(color).
			SingleLine().Grow(1).Tooltip(text)
		jui.IconButton(c, jui.IconRefresh, "restart terminal", "重启", false,
			func() { a.restartShell(item) })
	})
}

func (a *App) terminalLoadingState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		a.spinner(c, "terminal", t.TextMuted)
	})
}

func (a *App) terminalFailedState(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, jui.IconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, item.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(item.err)
		jui.IconButton(c, jui.IconRefresh, "retry terminal", "重连原会话", a.stopping || a.hcReconnecting,
			func() { a.retryShell(item) })
	})
}

func (a *App) terminalEmptyState(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Children(func() {
		ui.Icon(c, jui.IconPrompt).FontSize(26).TextColor(t.TextMuted).
			Label("no terminal").Tooltip(item.name)
		jui.IconButton(c, jui.IconRefresh, "start terminal", "启动", a.stopping,
			func() { a.restartShell(item) })
	})
}
