package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

const (
	// The secondary stream keeps a fixed slice of the wide inspector, below
	// a thin divider and its own quiet header.
	terminalSecondaryHeight     float32 = 160
	terminalSecondaryHeadHeight float32 = 30
	terminalDividerHeight       float32 = 6
)

// An open shackle reads as "typing is live"; the closed lock of
// iconLock marks a read-only observe stream.
var iconTerminalUnlock = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 9.9-1"/></svg>`)

// terminalPanelView is the Terminal tab: one head that names and switches
// the run, then the live surface and, when wide, a fixed companion.
func (a *App) terminalPanelView(c *ui.Context) {
	if a.chatIsRemote(a.active()) {
		a.remoteTerminalPanelView(c)
		return
	}
	// The floating card is always 252 DIP wide, so a companion stream stacks
	// below the primary one there instead of being a wide-pane-only action.
	// The docked column keeps the old rule: pairing appears when it is wide.
	a.setTerminalWorkspaceWide(!a.inspector.docked || a.inspectorWide(c))
	a.syncTerminalPanel()
	a.terminalPanelHead(c)
	if item := a.terminals.panel; item != nil {
		a.terminalBody(c, item)
		return
	}
	if a.terminalWorkspace.wide {
		a.terminalWorkspaceView(c)
		return
	}
	a.terminalPaneView(c, &a.terminal)
}

// terminalPanelHead is the one page header: the run picker with its
// terminal address, then the stream's controls.
func (a *App) terminalPanelHead(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal
	item := a.terminals.panel
	ui.Row(c).Label("terminal panel header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		if item != nil {
			a.terminalPersonalPicker(c, item)
			a.terminalPersonalStatusGlyph(c, item)
		} else {
			a.terminalRunPicker(c, st)
			if st.address != "" {
				terminalChip(c, st.address)
			}
			a.terminalStatusGlyph(c, st)
		}
		ui.Spacer(c)
		if item != nil {
			a.terminalPersonalLockButton(c, item)
		} else {
			a.terminalLockButton(c, st)
		}
		a.terminalNewButton(c)
		if item != nil {
			iconButton(c, iconRefresh, "refresh terminal", "重新连接终端", item.phase == shellStarting,
				func() { a.refreshPanelTerminal(item) })
		} else {
			iconButton(c, iconRefresh, "refresh terminal", "重新连接终端", st.address == "",
				func() { a.retryTerminalFor(st) })
		}
		iconButton(c, iconEsc, "close terminal", "收起检查器", false,
			func() { a.closeTerminalPane(st) })
	})
}

func (a *App) terminalPersonalPicker(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	runs := a.terminalWorkspaceRuns()
	if len(runs) == 0 {
		ui.Text(c, item.name).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().MaxWidth(180).Tooltip("个人终端：" + item.name)
		return
	}
	choice := ""
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Padding(3, 7).Radius(6).Border(0.5, t.Border).Background(raisedSurface(t)).
		Label("terminal personal picker").Tooltip("个人终端：" + item.name + "；可切换回 run").
		Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconTerminal).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, item.name).FontSize(textSize(textInterface, 0)).MaxWidth(180).SingleLine()
		ui.Icon(c, iconDown).FontSize(10).TextColor(t.TextMuted)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(8).Border(0.5, t.Border).Background(raisedSurface(t)).
			Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
		ui.Scroll(c).Height(280).Children(func() {
			for _, run := range runs {
				r := run
				ui.Row(c).Gap(2).Radius(4).Children(func() {
					sel.Item(r.ID).Padding(4, 6).Radius(4).Grow(1).
						Label("select terminal " + r.ID).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							ui.Text(c, r.Title()).FontSize(textSize(textInterface, 0)).SingleLine()
						})
					})
					terminalChip(c, r.Terminal)
				})
			}
		})
	})
	if sel.Trigger.Changed() {
		a.leaveTerminalPanel()
		a.selectRun(choice)
		a.terminalWorkspace.focus = &a.terminal
	}
}

func (a *App) terminalPersonalStatusGlyph(c *ui.Context, item *terminalItem) {
	theme := c.Theme()
	switch item.phase {
	case shellStarting, shellReconnecting:
		a.spinner(c, "terminal", theme.TextMuted)
	case shellFailed:
		ui.Icon(c, iconAlert).FontSize(12).TextColor(theme.Danger).Tooltip(item.err)
	case shellExited:
		ic, color, tip := terminalExitIcon(theme, item.exitErr)
		ui.Icon(c, ic).FontSize(12).TextColor(color).Tooltip(tip)
	}
}

func (a *App) terminalPersonalLockButton(c *ui.Context, item *terminalItem) {
	theme := c.Theme()
	ic := iconTerminalUnlock
	color, tip := theme.TextMuted, "锁定终端：停止发送按键和尺寸"
	if item.observe {
		ic = iconLock
		color, tip = theme.Warning, "已锁定：只读观察；解开后可输入"
	}
	disabled := item.jijmHost != "" || item.phase == shellStarting
	iconButtonTinted(c, ic, "lock terminal", tip, color, disabled,
		func() { a.togglePanelTerminalLock(item) })
}

func (a *App) terminalNewButton(c *ui.Context) {
	t := c.Theme()
	available, tip := a.terminalNewButtonState()
	b := ui.ButtonBase(c).Padding(4).Radius(6).Label("new terminal inspector").Tooltip(tip).
		Disabled(!available).Children(func() {
		ui.Icon(c, iconPlus).FontSize(12).TextColor(t.TextMuted)
	})
	if !available {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && available {
		a.newTerminalInPanel()
	}
}

// terminalRunPicker names the primary run. Its popup switches the run and,
// in the wide inspector, opens a second stream below.
func (a *App) terminalRunPicker(c *ui.Context, st *terminalPanelState) {
	t := c.Theme()
	runs := a.terminalWorkspaceRuns()
	if len(runs) == 0 {
		ui.Text(c, "选择 run").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
		return
	}
	choice := st.runID
	if choice == "" {
		// The placeholder must name a run that is actually in this list, not
		// a global selection that may belong to another chat.
		if target, ok := a.terminalTarget(); ok {
			choice = target.ID
		}
	}
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Padding(3, 7).Radius(6).Border(0.5, t.Border).Background(raisedSurface(t)).
		Label("terminal run picker").Tooltip("切换主终端").
		Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted)
		title := choice
		if r, ok := terminalRunByID(runs, choice); ok {
			title = r.Title()
		}
		ui.Text(c, title).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(180)
		ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted)
	})
	if sel.Trigger.Hovered() {
		sel.Trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		ui.Scroll(c).MaxHeight(280).Children(func() {
			for _, r := range runs {
				run := r
				ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
					item := sel.Item(run.ID).Padding(4, 6).Radius(4).
						Label("select terminal " + run.ID).Grow(1)
					if item.Highlighted() {
						item.Background(t.SurfaceHover)
					}
					item.Children(func() {
						ui.Text(c, run.Title()).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1)
						terminalChip(c, run.Terminal)
					})
					if a.terminalWorkspace.wide {
						paired := a.terminalWorkspace.secondID == run.ID
						self := run.Terminal == a.terminal.address
						tip := "在下方打开；最多两个连接"
						switch {
						case self:
							tip = "主终端已在此视图中"
						case paired:
							tip = "已在此视图中"
						}
						iconButton(c, iconPlus, "pair terminal "+run.ID, tip, self || paired,
							func() { a.chooseTerminalCompanion(run) })
					}
				})
			}
		})
	})
	if sel.Trigger.Changed() {
		a.selectRun(choice)
		a.terminalWorkspace.focus = &a.terminal
	}
}

// terminalPaneView is one pane's body: the live screen or its current
// state. The head above the pane names the run, not this.
func (a *App) terminalPaneView(c *ui.Context, t *terminalPanelState) {
	switch t.phase {
	case terminalConnecting:
		// The head's spinner is the whole state; a second one here would
		// only repeat it.
	case terminalRetrying:
		a.terminalRetryingStateFor(t, c)
	case terminalFailed:
		a.terminalFailedStateFor(t, c)
	case terminalLive, terminalExited:
		if t.screen == nil {
			a.terminalEmptyStateFor(t, c)
			return
		}
		a.applyTerminalFont(t.screen, &t.font)
		theme := c.Theme()
		screen := t.screen
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			if t.phase == terminalExited {
				a.terminalExitedBanner(c, t)
				if t.screen == nil {
					// The banner's reconnect ran during this build and dropped
					// the old screen; the connecting head is the whole state now.
					return
				}
				screen = t.screen
			}
			ui.Column(c).Grow(1).MinHeight(0).Children(func() {
				view := screen.View(c).Fill()
				if t.phase == terminalExited {
					// The screen is a record now: it takes no focus and no keys.
					view.IgnoreInput(true)
				} else if a.terminalWorkspace.focus == t {
					view.Focus()
					a.terminalWorkspace.focus = nil
				}
				// The board's quiet status line: the address and the grid the
				// stream is actually laid out at.
				if cols, rows := screen.Size(); cols > 0 && rows > 0 && t.address != "" {
					ui.Text(c, fmt.Sprintf("%s · %d×%d", t.address, cols, rows)).
						Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(theme.TextMuted).
						SingleLine().Absolute().Top(10).Right(12).Shrink(0)
				}
			})
		})
		if !t.observe && t.screen == screen {
			// The view laid the terminal out in the last frame; keep that
			// size for the next attach.
			if cols, rows := screen.Size(); cols > 0 && rows > 0 {
				t.cols, t.rows = cols, rows
			}
		}
	default:
		a.terminalEmptyStateFor(t, c)
	}
}

func (a *App) terminalStatusGlyph(c *ui.Context, st *terminalPanelState) {
	theme := c.Theme()
	switch st.phase {
	case terminalConnecting:
		a.spinner(c, "terminal", theme.TextMuted)
	case terminalRetrying:
		a.spinner(c, "terminal", theme.Warning)
	case terminalLive:
		// The live surface is the state; the board keeps the head quiet.
	case terminalExited:
		ic, color, tip := terminalExitIcon(theme, st.exitErr)
		ui.Icon(c, ic).FontSize(12).TextColor(color).Tooltip(tip)
	}
}

func (a *App) terminalLockButton(c *ui.Context, st *terminalPanelState) {
	theme := c.Theme()
	ic := iconTerminalUnlock
	color, tip := theme.TextMuted, "锁定终端：停止发送按键和尺寸"
	if st.observe {
		ic = iconLock
		color, tip = theme.Warning, "已锁定：只读观察；解开后可输入"
	}
	iconButtonTinted(c, ic, "lock terminal", tip, color, false,
		func() { a.toggleTerminalObserveFor(st) })
}

// terminalExitIcon names why the stream ended; the reason's own text is
// the tooltip, not a sentence in the panel.
func terminalExitIcon(t *ui.Theme, err error) (*ui.SVG, ui.Color, string) {
	clean, tip := terminalExitSummary(err)
	if clean {
		return iconCheck, t.Success, tip
	}
	return iconAlert, t.Danger, tip
}

// terminalExitedBanner puts the exit visible in the body, where the last
// screen stays readable, and offers the reconnect that a finished stream
// needs before typing means anything again.
func (a *App) terminalExitedBanner(c *ui.Context, t *terminalPanelState) {
	theme := c.Theme()
	ic, color, tip := terminalExitIcon(theme, t.exitErr)
	ui.Row(c).Gap(8).Padding(6, 12).FillWidth().Shrink(0).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(theme.Border).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color).Shrink(0)
		ui.Text(c, terminalExitText(t.exitErr)).FontSize(textSize(textInterface, 0)).TextColor(theme.Text).
			SingleLine().Grow(1).MinWidth(0).Tooltip(tip)
		b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("reconnect terminal").
			Tooltip("重新连接这个终端").Children(func() {
			ui.Text(c, "重新连接").FontSize(textSize(textInterface, 0)).TextColor(theme.Accent)
		})
		b.BorderWidth(0.5).BorderColor(theme.Border).Shrink(0)
		if b.Hovered() {
			b.Background(theme.SurfaceHover)
		}
		if b.Clicked() {
			a.retryTerminalFor(t)
		}
	})
}

// terminalRetryingState shows the automatic reconnect without losing the
// reason it is needed; the tooltip carries the transport error.
func (a *App) terminalRetryingStateFor(t *terminalPanelState, c *ui.Context) {
	theme := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		a.spinner(c, "terminal", theme.Warning)
		ui.Text(c, "重连中…").FontSize(textSize(textInterface, 0)).TextColor(theme.TextMuted).
			SingleLine().Grow(1).Tooltip(t.err)
	})
}

func (a *App) terminalFailedStateFor(t *terminalPanelState, c *ui.Context) {
	theme := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(theme.Danger)
		ui.Text(c, t.err).FontSize(textSize(textInterface, 0)).TextColor(theme.Danger).
			SingleLine().Grow(1).Tooltip(t.err)
		iconButton(c, iconRefresh, "retry terminal", "重试", false, func() { a.retryTerminalFor(t) })
	})
}

func (a *App) terminalEmptyStateFor(t *terminalPanelState, c *ui.Context) {
	theme := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, iconTerminal).FontSize(26).TextColor(theme.TextMuted).
			Label("no terminal target").Tooltip("选择一个运行")
		ui.Text(c, "终端").FontSize(textSize(textInterface, 1)).TextColor(theme.Text).Tooltip("选择一个运行")
		ui.Text(c, "选择一个运行").FontSize(textSize(textInterface, 0)).TextColor(theme.TextMuted)
	})
}
