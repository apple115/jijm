package app

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// The sidebar's 终端 section: one row per personal terminal, after the
// project and chat lists and before the footer. The + control starts a new
// terminal; a row shows its state point, its name, and the machine when it is
// not this one. Clicking a row opens the terminal's page in the chat column;
// the row's menu renames, restarts or closes it.

// terminalsAvailable reports whether the list can start a terminal: this
// machine's hc is connected, a paired host's link is online, or a test drives
// the section through its own client.
func (a *App) terminalsAvailable() bool {
	if a.stopping {
		return false
	}
	return len(a.terminalOnlineOptions()) > 0
}

// sidebarTerminalsSection draws the section head with its + control, the empty
// state, and one row per terminal.
func (a *App) sidebarTerminalsSection(c *ui.Context) {
	t := c.Theme()
	state := a.terminalsView()
	available := a.terminalsAvailable()
	globals := a.globalTerminals()
	count := len(globals)
	tip := fmt.Sprintf("自己的终端 · %d 个", count)
	if !available {
		tip = "hc 未连接，无法新建终端"
	}
	ui.Row(c).FillWidth().Height(sidebarSectionHeight).Padding(0, 8).
		AlignItems(ui.Center).Shrink(0).Label("terminals section row").Tooltip(tip).Children(func() {
		ui.Text(c, "终端").FontSize(textSize(textInterface, -2)).FontWeight(600).
			TextColor(inkTertiaryColor(t)).SingleLine().Grow(1).Tooltip(tip)
		if count > 0 {
			ui.Text(c, fmt.Sprint(count)).Font("monospace").
				FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).Shrink(0).Tooltip(tip)
		}
		b := ui.ButtonBase(c).Width(20).Height(18).Radius(4).Center().
			Label("new terminal").Tooltip("新建终端（⌘T）").Disabled(!available).Children(func() {
			ui.Text(c, "+").FontSize(textSize(textInterface, 1)).FontWeight(500).TextColor(t.TextMuted)
		})
		if !available {
			b.Opacity(0.35)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && available {
			a.newTerminalFromSidebar()
		}
		ui.Popover(c, b, &state.picker, func() {
			a.terminalHostPickerPanel(c)
		})
	})
	if !available {
		// An outage disables the + control and says why, but the rows stay:
		// their last known state is still the person's own record of what is
		// running.
		ui.Text(c, "hc 未连接").FontSize(textSize(textInterface, -1)).
			TextColor(t.TextMuted).Padding(2, 8, 4, 8).Tooltip("在终端运行 hc server start 后重启 jijm")
	}
	if count == 0 {
		if available {
			a.sidebarTerminalsEmpty(c)
		}
		return
	}
	// The Cmd+K filter reaches the terminals too: a name or a machine that
	// matches keeps its row, and an empty result says so rather than looking
	// like a list that lost its terminals.
	shown := 0
	for _, item := range globals {
		if !filterMatch(a.sidebarFilter, item.name, item.machineLabel()) {
			continue
		}
		a.sidebarTerminalRow(c, item, available)
		shown++
	}
	if shown == 0 {
		ui.Text(c, "无匹配终端").
			FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Padding(2, 8, 4, 8)
	}
}

// sidebarTerminalsEmpty is the section's quiet empty state and its one way in.
func (a *App) sidebarTerminalsEmpty(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(2).Padding(2, 8, 6, 8).Label("terminals empty").Children(func() {
		ui.Text(c, "还没有终端").FontSize(textSize(textInterface, -1)).
			TextColor(t.TextMuted).SingleLine()
		b := ui.ButtonBase(c).Height(24).Radius(6).Padding(0, 6).Gap(5).
			Label("new terminal empty").Tooltip("新建终端（⌘T）").Children(func() {
			ui.Icon(c, iconPlus).FontSize(11).TextColor(t.TextMuted)
			ui.Text(c, "新建终端").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted)
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.newTerminalFromSidebar()
		}
	})
}

// sidebarTerminalRow is one terminal: its state point, its name and, on
// another machine, that machine. hcActions is false while hc is unreachable:
// the row stays readable but restart and close cannot pretend to reach it.
func (a *App) sidebarTerminalRow(c *ui.Context, item *terminalItem, hcActions bool) {
	t := c.Theme()
	status := terminalStatusText(item)
	tip := item.name + "\n" + item.machineLabel()
	if item.cwd != "" {
		tip += "\n" + item.cwd
	}
	tip += "\n" + status
	selected := a.terminals.selected == item
	b := ui.ButtonBase(c).FillWidth().Height(sidebarRowHeight).Padding(0, 8).Radius(6).
		Gap(7).AlignItems(ui.Center).Shrink(0).Label("sidebar terminal " + item.name).Tooltip(tip).
		Children(func() {
			a.sidebarTerminalStatusDot(c, item)
			ui.Text(c, item.name).FontSize(textSize(textInterface, 0)).SingleLine().
				MinWidth(0).Grow(1).Tooltip(tip)
			if machine := item.machineLabel(); machine != "本机" {
				ui.Text(c, machine).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(t.TextMuted).SingleLine().Shrink(0).Tooltip(tip)
			}
		})
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item("重命名").Disabled(a.stopping || item.key() == "").
			Tooltip("终端启动后才能重命名").Chosen() {
			a.openRename(renameTerminalKind, item.key(), item.name)
		}
		if m.Item("重启").Disabled(a.stopping || a.hcReconnecting || !hcActions).Chosen() {
			a.restartShell(item)
		}
		m.Separator()
		if m.Item("关闭").Disabled(a.stopping || !hcActions).Chosen() {
			a.closeShell(item)
		}
	})
	bg, _ := sidebarRowLook(t, selected, b.Hovered())
	if bg != ui.Transparent {
		b.Background(bg)
	}
	if b.Clicked() {
		a.selectTerminal(item)
	}
}

// sidebarTerminalStatusDot is the row's leading state point, in the same
// colours every terminal surface uses: green live, quiet exited, red failed.
func (a *App) sidebarTerminalStatusDot(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	icon, color, size := iconDot, t.TextMuted, float32(6)
	switch item.phase {
	case shellStarting, shellReconnecting:
		icon, color, size = iconLoader, t.Warning, 11
	case shellLive:
		icon, color, size = iconDot, t.Success, 6
	case shellExited:
		icon, color = iconDot, t.TextMuted
	case shellFailed:
		icon, color, size = iconAlert, t.Danger, 11
	}
	el := ui.Icon(c, icon).FontSize(size).TextColor(color).Shrink(0).
		Label("terminal dot " + terminalPhaseWord(item.phase)).Tooltip(terminalStatusText(item))
	if !c.Preferences().ReduceMotion && (item.phase == shellStarting || item.phase == shellReconnecting) {
		el.Rotate(el.Loop("terminal row "+item.name, time.Second, ui.Linear) * 360)
	}
}

// terminalHostPickerPanel is the machine chooser the + control opens when more
// than one machine is online. It is the same small panel the bot and chat host
// pickers use, in the same ink and rhythm.
func (a *App) terminalHostPickerPanel(c *ui.Context) {
	t := c.Theme()
	panel := ui.Column(c).Label("terminal host chooser").Width(228).Padding(6).Radius(10).
		Background(t.Background).BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
	panel.Children(func() {
		ui.Text(c, "在哪个机器新建终端").Label("terminal host chooser heading").
			FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Padding(6, 8, 4, 8)
		for _, option := range a.terminalHostOptions() {
			label := hostOptionLabel(option)
			// A paired host that is offline stays listed so the choice is
			// visible, but it cannot start a terminal now.
			tip := label
			if hostShellMachine(option) && !option.Online {
				tip += " · host 离线"
			}
			row := ui.ButtonBase(c).FillWidth().Padding(7, 8).Radius(6).
				Label("terminal host " + label).Tooltip(tip).Disabled(!option.Online)
			if option.Online && row.Hovered() {
				row.Background(t.SurfaceHover)
			}
			row.Children(func() {
				ui.Text(c, label).FontSize(textSize(textInterface, 0)).Grow(1).
					SingleLine().MinWidth(0)
				if !option.Online {
					ui.Text(c, "离线").FontSize(textSize(textInterface, -1)).
						TextColor(t.TextMuted).Shrink(0)
				}
			})
			if option.Online && row.Clicked() {
				a.terminals.picker = false
				a.newTerminalTarget(option)
			}
		}
	})
}
