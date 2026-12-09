package app

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// The sidebar's 终端 section: one row per personal terminal, after the
// project and chat lists and before the footer. The + control starts a new
// terminal; a row shows its state point, its name, and the machine when it is
// not this one. Clicking a row opens the terminal's page in the chat column;
// the row's menu renames, restarts or closes it.

// sidebarTerminalRow is one terminal: its state point, its name and, on
// another machine, that machine. hcActions is false while hc is unreachable:
// the row stays readable but restart and close cannot pretend to reach it.
func (a *App) sidebarTerminalRow(item *terminalItem, hcActions bool, tr s.Attr) {
	c := ui.Current()
	t := c.Theme()
	status := terminalStatusText(item)
	tip := item.name + "\n" + item.machineLabel()
	if item.cwd != "" {
		tip += "\n" + item.cwd
	}
	tip += "\n" + status
	selected := sel(a, func() bool { return a.terminals.selected == item })
	machine := sel(a, func() string { return item.machineLabel() })
	b := ui.ButtonBase().Key("sidebar-term:"+terminalRowKey(item)).Style(tr,
		s.Width(s.Fill), s.Height(sidebarRowHeight), s.Padding(0, 8, 0, 18), s.Radius(sidebarRowRadius), s.Gap(8), s.Align(s.Center), s.NoShrink(true),
		s.When(func() bool { return selected.Get() }, sidebarActiveRow(t)),
		s.When(func() bool { return !selected.Get() }, s.Hover(s.Background(sidebarHoverFill(t)))),
	).Label("sidebar terminal " + item.name).Tooltip(tip).
		Children(func() {
			a.sidebarTerminalStatusDot(item)
			ui.Text(item.name).Style(s.FontSize(13), s.FontWeight(500), s.SingleLine(true), s.MinWidth(0), s.Grow(1),
				s.TextColor(func() s.Color { return sidebarRowInk(t, selected.Get()) })).Tooltip(tip)
			ui.Show(func() bool { return machine.Get() != "本机" }, func() {
				ui.Text(machine).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
					TextMuted), s.SingleLine(true), s.NoShrink(true)).Tooltip(tip)
			})
		})
	b.ContextMenu(func(m *ui.Menu) {
		m.Item("重命名").Disabled(a.stopping || item.key() == "").
			Tooltip("终端启动后才能重命名").OnClick(func() {
			a.openRename(renameTerminalKind, item.key(), item.name)
			a.publishUI()
		})
		m.Item("重启").Disabled(a.stopping || a.hcReconnecting || !hcActions).OnClick(func() {
			a.restartShell(item)
			a.publishUI()
		})
		m.Separator()
		m.Item("关闭").Disabled(a.stopping || !hcActions).OnClick(func() {
			a.closeShell(item)
			a.publishUI()
		})
	})
	b.OnClick(func() {
		a.selectTerminal(item)
	})
}

// sidebarTerminalStatusDot is the row's leading state point, in the same
// colours every terminal surface uses: green live, quiet exited, red failed.
func (a *App) sidebarTerminalStatusDot(item *terminalItem) {
	c := ui.Current()
	reduceMotion := c.Preferences().ReduceMotion
	ui.DynamicOn(sel(a, func() shellPhase { return item.phase }).Get, func(phase shellPhase) {
		icon, color, size := jui.IconDot, s.Palette.TextMuted, float32(7)
		switch phase {
		case shellStarting, shellReconnecting:
			icon, color, size = jui.IconLoader, s.Palette.Warning, 11
		case shellLive:
			icon, color, size = jui.IconDot, s.Palette.Success, 7
		case shellExited:
			icon, color = jui.IconDot, s.Palette.TextMuted
		case shellFailed:
			icon, color, size = jui.IconAlert, s.Palette.Danger, 11
		}
		el := ui.Icon(icon).Style(s.FontSize(size), s.TextColor(color), s.NoShrink(true)).
			Label("terminal dot " + terminalPhaseWord(phase)).Tooltip(terminalStatusText(item))
		if !reduceMotion && (phase == shellStarting || phase == shellReconnecting) {
			spin := ui.Loop(time.Second, ui.Linear)
			el.Style(s.Rotate(func() float32 { return spin.Get() * 360 }))
		}
	})
}

// terminalHostPickerPanel is the machine chooser the + control opens when more
// than one machine is online. It is the same small panel the bot and chat host
// pickers use, in the same ink and rhythm.
func (a *App) terminalHostPickerPanel() {
	options := selFunc(a, func() []terminalHostOption { return a.terminalHostOptions() }, terminalsSameHostOptions)
	panel := ui.Column().Label("terminal host chooser").Style(s.Width(228), s.Padding(6))
	panel.Children(func() {
		ui.Text("在哪个机器新建终端").Label("terminal host chooser heading").
			Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(6, 8, 4, 8))
		ui.For(options, func(option terminalHostOption) string {
			if option.HostID != "" {
				return option.HostID
			}
			return "machine:" + option.Name
		}, func(option terminalHostOption) {
			label := hostOptionLabel(option)
			// A paired host that is offline stays listed so the choice is
			// visible, but it cannot start a terminal now.
			tip := label
			if hostShellMachine(option) && !option.Online {
				tip += " · host 离线"
			}
			row := ui.ButtonBase().Style(s.Width(s.Fill), s.Padding(7, 8), s.Radius(6),
				s.When(option.Online, s.Hover(s.Background(s.Palette.SurfaceHover)))).
				Label("terminal host " + label).Tooltip(tip).Disabled(!option.Online)
			row.Children(func() {
				ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.Grow(1), s.SingleLine(true), s.MinWidth(0))
				ui.Show(!option.Online, func() {
					ui.Text("离线").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
						TextMuted), s.NoShrink(true))
				})
			})
			row.OnClick(func() {
				if !option.Online {
					return
				}
				a.terminals.picker = false
				a.newTerminalTarget(option)
				a.publishUI()
			})
		})
	})
}

func terminalsSameHostOptions(a, b []terminalHostOption) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
