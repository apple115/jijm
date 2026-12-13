package app

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) terminalActions(m *ui.Menu, item *terminalItem) {
	m.Item(i18n.T("Rename", "重命名")).Icon(jui.IconPencilMenu).Disabled(a.stopping || item.key() == "").OnClick(func() {
		a.openRename(renameTerminalKind, item.key(), item.name)
		a.publishUI()
	})
	m.Item(i18n.T("Restart terminal", "重启终端")).Icon(jui.IconRefreshMenu).Disabled(a.stopping || a.hcReconnecting && item.jijmHost == "").OnClick(func() {
		a.restartShell(item)
		a.publishUI()
	})
	m.Separator()
	closeLabel := i18n.T("End terminal process", "结束终端进程")
	switch {
	case item.phase == shellExited:
		closeLabel = i18n.T("Close terminal", "关闭终端")
	case item.jijmHost != "" && item.remoteAddress == "":
		closeLabel = i18n.T("Close view", "关闭视图")
	}
	m.Item(closeLabel).Icon(jui.IconTrashMenu).Disabled(a.stopping).OnClick(func() {
		a.closeShell(item)
		a.publishUI()
	})
}

func (a *App) terminalStatusDot(item *terminalItem) {
	c := ui.Current()
	reduceMotion := c.Preferences().ReduceMotion
	ui.DynamicOn(sel(a, func() shellPhase { return item.phase }).Get, func(phase shellPhase) {
		label := "terminal dot " + terminalPhaseWord(phase)
		tip := func() string { return terminalStatusText(item) }
		if phase == shellLive || phase == shellExited || phase == shellIdle {
			color := s.Palette.TextMuted
			if phase == shellLive {
				color = s.Palette.Success
			}
			ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(color), s.NoShrink(true)).Label(label).Tooltip(tip)
			return
		}
		icon, color := jui.IconLoader, s.Palette.Warning
		if phase == shellFailed {
			icon, color = jui.IconAlert, s.Palette.Danger
		}
		el := ui.Icon(icon).Style(s.FontSize(11), s.TextColor(color), s.NoShrink(true)).Label(label).Tooltip(tip)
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
