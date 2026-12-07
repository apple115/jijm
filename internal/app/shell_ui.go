package app

import (
	"time"

	s "github.com/egoist/mygo/style"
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
func (a *App) terminalPageView() {
	item := a.terminals.selected
	if item == nil {
		return
	}

	ui.Column().Label("terminal page").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		a.terminalPageHeader(item)
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(s.Palette.Background)).Children(func() {
			a.terminalBody(item)
		})
	})
}

// terminalPageHeader is the page's one quiet row: the name, its machine and
// state, then restart and close. It drags the window like the chat header so
// the top band still works.
func (a *App) terminalPageHeader(item *terminalItem) {
	ui.Row().Label("terminal page header").Style(s.Height(jui.ChatHeaderHeight), s.NoShrink(true), s.Width(s.Fill), s.Gap(8), s.Padding(0, 14), s.Align(s.Center), s.Background(s.Palette.
		Background), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0, 0, 0.5, 0)).DragWindow().Children(func() {
		workbenchRebuild(a.workbenchRepaint(), func() {
			status := terminalStatusText(item)
			tip := item.name + "\n" + item.machineLabel()
			if item.cwd != "" {
				tip += "\n" + item.cwd
			}
			tip += "\n" + status
			ui.Icon(jui.IconPrompt).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(item.name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MaxWidth(220)).Tooltip(tip).Label("terminal page name " + item.name)
			jui.Hairline(s.Palette.Border, true).Style(s.Height(14), s.Width(1), s.Margin(0, 2)).Label("terminal title divider")
			ui.Text(item.machineLabel()).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).Tooltip(tip)
			a.terminalStatusMark(item)
			ui.Spacer()
			cleanup := sel(a, func() string { return a.shellCleanupError() })
			ui.Show(func() bool { return cleanup.Get() != "" }, func() {
				ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.Warning)).Tooltip(cleanup)
			})
			terminalHeaderIcon(jui.IconRefresh, "restart terminal", "重启终端", a.stopping || a.hcReconnecting,
				func() { a.restartShell(item) })
			closeTip := "关闭终端（结束进程）"
			if item.jijmHost != "" {
				// The program runs on the paired host, which keeps it: this ends
				// only the view.
				closeTip = "关闭这个终端视图（host 上的终端继续运行）"
			}
			terminalHeaderIcon(jui.IconTrash, "close terminal", closeTip, a.stopping,
				func() { a.closeShell(item) })
		})
	})
}

func terminalHeaderIcon(ic *ui.SVG, label, tip string, disabled bool, fn func()) {
	hovered := ui.NewSignal(false)
	b := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(5), s.Align(s.Center), s.Justify(s.Center),
		s.When(!disabled, s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label(label).Tooltip(tip)
	b.OnHover(func(in bool) { hovered.Set(in) })
	b.Children(func() {
		jui.HoverIcon(ic, 12, hovered)
	})
	b.OnClick(func() {
		if disabled {
			return
		}
		fn()
	})
}

// shellTerminalMarkKey is the header's status: the phase and the words it shows.
type shellTerminalMarkKey struct {
	phase shellPhase
	text  string
}

// terminalStatusMark is the header's state dot and word, in the list's own
// status colours.
func (a *App) terminalStatusMark(item *terminalItem) {
	c := ui.Current()
	reduceMotion := c.Preferences().ReduceMotion
	mark := sel(a, func() shellTerminalMarkKey {
		return shellTerminalMarkKey{phase: item.phase, text: terminalStatusText(item)}
	})
	ui.DynamicOn(mark.Get, func(mark shellTerminalMarkKey) {
		text := mark.text
		icon, color, size := jui.IconDot, s.Palette.TextMuted, float32(6)
		switch mark.phase {
		case shellStarting:
			icon, size = jui.IconLoader, 11
		case shellReconnecting:
			icon, color, size = jui.IconLoader, s.Palette.Warning, 11
		case shellLive:
			icon, color, size = jui.IconDot, s.Palette.Success, 6
		case shellExited:
			icon, color = jui.IconDot, s.Palette.TextMuted
		case shellFailed:
			icon, color, size = jui.IconAlert, s.Palette.Danger, 11
		}
		el := ui.Icon(icon).Style(s.FontSize(size), s.TextColor(color)).
			Label("terminal status " + terminalPhaseWord(mark.phase)).Tooltip(text)
		if !reduceMotion && (mark.phase == shellStarting || mark.phase == shellReconnecting) {
			spin := ui.Loop(time.Second, ui.Linear)
			el.Style(s.Rotate(func() float32 { return spin.Get() * 360 }))
		}
		ui.Text(text).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(color), s.SingleLine(true), s.Shrink(1), s.MaxWidth(260)).Tooltip(text)
	})
}

// shellTerminalBodyKey is what the terminal page shows: the phase and the words
// that explain a failure or an exit.
type shellTerminalBodyKey struct {
	phase shellPhase
	text  string
}

// terminalBody is the selected terminal's live surface: the emulator when it
// runs, and the state that explains a start, a failure or an exit otherwise.
func (a *App) terminalBody(item *terminalItem) {
	body := sel(a, func() shellTerminalBodyKey {
		text := item.err
		if item.phase == shellExited {
			text, _ = shellExitSummary(item.exitErr)
		}
		return shellTerminalBodyKey{phase: item.phase, text: text}
	})
	ui.DynamicOn(body.Get, func(body shellTerminalBodyKey) {
		switch body.phase {
		case shellStarting:
			a.terminalLoadingState()
		case shellFailed:
			ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				a.terminalScreenView(item, false)
				a.terminalFailedState(item)
			})
		case shellLive:
			a.terminalScreenView(item, true)
		case shellReconnecting:
			// Keep the last screen: it is still the person's output. The header
			// spinner is the state, and no keys are claimed while the stream is
			// down, so typing cannot look as if it reached the shell.
			a.terminalScreenView(item, false)
		case shellExited:
			ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				a.terminalScreenView(item, false)
				a.terminalExitState(item)
			})
		default:
			a.terminalEmptyState(item)
		}
	})
}

// terminalScreenView draws the emulator with the terminal theme every other
// terminal surface uses.
func (a *App) terminalScreenView(item *terminalItem, focus bool) {
	if item.screen == nil {
		return
	}
	a.applyTerminalFont(item.screen, &a.shell.font)
	observe := sel(a, func() bool { return item.observe })
	ui.DynamicOn(observe.Get, func(observe bool) {
		ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
			view := item.screen.View().Style(s.Width(s.Fill), s.Height(s.Fill))
			if observe {
				view.IgnoreInput(true)
				return
			}
			if focus {
				// Opening the page explicitly takes focus even if the view's
				// identity survived; spend the request once so later clicks keep
				// focus where the person put it.
				if a.shell.wantFocus {
					view.AutoFocus()
					a.shell.wantFocus = false
				}
			}
		})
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

func (a *App) terminalExitState(item *terminalItem) {
	text, ok := shellExitSummary(item.exitErr)
	color := s.Palette.Danger
	ic := jui.IconAlert
	if ok {
		color, ic = s.Palette.Success, jui.IconCheck
	}
	ui.Row().Style(s.Gap(6), s.Padding(8, 12), s.Align(s.Center), s.NoShrink(true), s.BorderColor(s.Palette.
		Border), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
		ui.Icon(ic).Style(s.FontSize(12), s.TextColor(color))
		ui.Text(text).Style(s.Font("monospace"), s.FontSize(textSize(textCode, 0)), s.TextColor(color), s.SingleLine(true), s.Grow(1)).Tooltip(text)
		jui.IconButton(jui.IconRefresh, "restart terminal", "重启", false,
			func() { a.restartShell(item) })
	})
}

func (a *App) terminalLoadingState() {
	ui.Row().Style(s.Gap(6), s.Padding(8, 12), s.Align(s.Center)).Children(func() {
		a.spinner("terminal", s.Palette.TextMuted)
	})
}

func (a *App) terminalFailedState(item *terminalItem) {
	ui.Row().Style(s.Gap(6), s.Padding(8, 12), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
		ui.Text(item.err).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.Grow(1)).Tooltip(item.err)
		jui.IconButton(jui.IconRefresh, "retry terminal", "重连原会话", a.stopping || a.hcReconnecting,
			func() { a.retryShell(item) })
	})
}

func (a *App) terminalEmptyState(item *terminalItem) {
	ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(jui.IconPrompt).Style(s.FontSize(26), s.TextColor(s.Palette.TextMuted)).
			Label("no terminal").Tooltip(item.name)
		jui.IconButton(jui.IconRefresh, "start terminal", "启动", a.stopping,
			func() { a.restartShell(item) })
	})
}
