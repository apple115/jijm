package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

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

func (a *App) terminalPageView(item *terminalItem) {
	ui.Column().Label("terminal page").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		a.terminalPageHeader(item)
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(4, 10, 8, 10)).Children(func() {
			a.terminalBody(item)
		})
	})
}

func (a *App) terminalPageHeader(item *terminalItem) {
	a.chatToolHeader("terminal page header", func() {
		picker := ui.ButtonBase().KeepFocus().Label("switch terminal").Style(
			s.Height(24), s.MinWidth(0), s.Shrink(1), s.Padding(0, 5), s.Gap(6), s.Align(s.Center), s.Radius(6),
			s.Hover(s.Background(s.Palette.SurfaceHover)))
		picker.Tooltip(func() string { return item.name + " · " + item.machineLabel() + "\n" + item.cwd }).Children(func() {
			a.terminalStatusDot(item)
			ui.DynamicOn(sel(a, func() string { return item.name }).Get, func(name string) {
				ui.Text(name).Label("terminal page name "+name).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
			})
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(9), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		})
		picker.PopoverMenuButton(func(m *ui.Menu) {
			sessions := a.terminalSessions()
			if len(sessions) == 0 {
				m.Item(i18n.T("No running terminals", "没有正在运行的终端")).Disabled(true)
				return
			}
			for _, term := range sessions {
				row := m.Item(term.name).Checked(term == item).Tooltip(terminalStatusText(term))
				if term.machineLabel() != "本机" {
					row.Trailing(term.machineLabel())
				}
				row.OnClick(func() {
					a.selectTerminal(term)
					a.publishUI()
				})
			}
		})
		ui.DynamicOn(sel(a, item.machineLabel).Get, func(host string) {
			if host != "本机" {
				ui.Text(host).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.MaxWidth(90), s.MinWidth(0), s.SingleLine(true)).Tooltip(host)
			}
		})
		ui.DynamicOn(sel(a, func() shellPhase { return item.phase }).Get, func(phase shellPhase) {
			if phase != shellLive {
				ui.Text(terminalPhaseWord(phase)).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true)).Tooltip(func() string { return terminalStatusText(item) })
			}
		})
		ui.Spacer()
		ui.DynamicOn(sel(a, a.shellCleanupError).Get, func(problem string) {
			if problem != "" {
				ui.Icon(jui.IconAlert).Style(s.FontSize(11), s.TextColor(s.Palette.Warning)).Tooltip(problem)
			}
		})
		plus := iconButton(iconPlus, "new terminal", i18n.T("New terminal (⌘T)", "新建终端 (⌘T)"), false, func() {
			a.newTerminalFromSidebar()
			a.publishUI()
		})
		workbenchPopover(plus, a.bindBool(&a.terminals.picker), func(ui.Element) { a.terminalHostPickerPanel() })
		more := ui.ButtonBase().KeepFocus().Label("terminal actions").Tooltip(i18n.T("Terminal actions", "终端操作")).Style(
			s.Width(24), s.Height(24), s.NoShrink(true), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
		more.Children(func() { ui.Icon(jui.IconMore).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)) })
		more.PopoverMenuButton(func(m *ui.Menu) { a.terminalActions(m, item) }, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.End}})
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
