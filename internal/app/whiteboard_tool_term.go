package app

import (
	"github.com/egoist/mygo/ui"
)

// whiteboardTerminalTool embeds a live personal terminal's existing screen. It
// does not own the PTY lifecycle: starting, reconnecting and ending stay with
// the host's terminal runtime, and a target without a live stream exposes the
// full existing terminal page bound to the captured item.
type whiteboardTerminalTool struct {
	target    whiteboardTerminalTarget
	wantFocus bool
	font      terminalFontState
	closed    bool
}

func (tool *whiteboardTerminalTool) open(target whiteboardTerminalTarget, runtime whiteboardTerminalRuntime) {
	tool.target = target
	tool.closed = false
	tool.wantFocus = true
	if runtime.Open != nil {
		runtime.Open(target.Item)
	}
}

func (tool *whiteboardTerminalTool) close() {
	tool.closed = true
}

func (tool *whiteboardTerminalTool) view(c *ui.Context, runtime whiteboardTerminalRuntime) {
	if tool.closed || tool.target.Item == nil {
		whiteboardToolUnavailable(c)
		return
	}
	item := tool.target.Item
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		tool.viewStatus(c, item, runtime)
		if item.screen != nil {
			tool.viewScreen(c, item, runtime)
			return
		}
		tool.viewState(c, item)
	})
}

func (tool *whiteboardTerminalTool) viewStatus(c *ui.Context, item *terminalItem, runtime whiteboardTerminalRuntime) {
	theme := c.Theme()
	status := terminalStatusText(item)
	color, ic := theme.TextMuted, iconDot
	switch item.phase {
	case shellStarting, shellReconnecting:
		color, ic = theme.Warning, iconLoader
	case shellLive:
		color, ic = theme.Success, iconDot
	case shellFailed:
		color, ic = theme.Danger, iconAlert
	}
	ui.Row(c).FillWidth().Height(24).Shrink(0).Padding(0, 10).Gap(6).
		AlignItems(ui.Center).Children(func() {
		ui.Icon(c, ic).FontSize(9).TextColor(color).Shrink(0)
		ui.Text(c, status).FontSize(textSize(textInterface, -1)).TextColor(color).Shrink(0)
		ui.Text(c, item.machineLabel()).Font("monospace").FontSize(textSize(textCode, -1.5)).
			TextColor(theme.TextMuted).SingleLine().MinWidth(0).Grow(1)
		if runtime.FullView != nil {
			whiteboardToolAction(c, iconExpand, "whiteboard terminal full view", "完整页",
				func() { runtime.FullView(item) })
		}
	})
}

func (tool *whiteboardTerminalTool) viewScreen(c *ui.Context, item *terminalItem, runtime whiteboardTerminalRuntime) {
	if runtime.ApplyFont != nil {
		runtime.ApplyFont(item.screen, &tool.font)
	}
	ui.Column(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
		view := item.screen.View(c).Fill()
		if item.phase != shellLive || item.observe {
			view.IgnoreInput(true)
			return
		}
		if tool.wantFocus {
			view.Focus()
			tool.wantFocus = false
		}
	})
}

func (tool *whiteboardTerminalTool) viewState(c *ui.Context, item *terminalItem) {
	theme := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(8).Padding(0, 16).Children(func() {
		switch item.phase {
		case shellStarting:
			ui.Icon(c, iconLoader).FontSize(22).TextColor(theme.TextMuted)
			ui.Text(c, "正在启动终端…").FontSize(textSize(textInterface, 0)).TextColor(theme.TextMuted)
		case shellReconnecting:
			ui.Icon(c, iconLoader).FontSize(22).TextColor(theme.Warning)
			ui.Text(c, "正在重连…").FontSize(textSize(textInterface, 0)).TextColor(theme.TextMuted)
		case shellFailed:
			ui.Icon(c, iconAlert).FontSize(22).TextColor(theme.Danger)
			ui.Text(c, item.err).FontSize(textSize(textInterface, 0)).TextColor(theme.Danger).
				SingleLine().Tooltip(item.err)
		case shellExited:
			text, ok := shellExitSummary(item.exitErr)
			color := theme.Danger
			if ok {
				color = theme.Success
			}
			ui.Icon(c, iconCheck).FontSize(22).TextColor(color)
			ui.Text(c, text).Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(color).SingleLine().Tooltip(text)
		default:
			ui.Icon(c, iconPrompt).FontSize(22).TextColor(theme.TextMuted)
			ui.Text(c, "终端未连接").FontSize(textSize(textInterface, 0)).TextColor(theme.TextMuted)
		}
	})
}
