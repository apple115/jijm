package app

import "github.com/egoist/mygo/ui"

// The right column is one inspector with icon tabs. Git keeps its own
// state and bindings (git_panel.go); Terminal attaches the selected run's
// live stream (terminal_panel.go); Files adds a read-only browser for the
// selected run or project (files_panel.go).
type inspectorTab uint8

const (
	inspectorGit inspectorTab = iota
	inspectorTerminal
	inspectorFiles
)

// inspectorState is the tab the column shows. Whether the column is open
// stays on gitPanelState.open, because that is also the Git load's
// lifetime.
type inspectorState struct {
	tab inspectorTab
}

func (a *App) inspectorView(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Width(gitPanelWidth).FillHeight().
		BorderWidth(0, 0, 0, 1).BorderColor(t.Border).Children(func() {
		a.inspectorTabs(c)
		switch a.inspector.tab {
		case inspectorTerminal:
			a.terminalPanelView(c)
		case inspectorFiles:
			a.filesPanelView(c)
		default:
			a.gitPanelHeader(c)
			a.gitPanelBody(c)
		}
	})
}

// inspectorTabs is the icon row. A selected tab is tinted and filled;
// future tools add one more glyph here.
func (a *App) inspectorTabs(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(2).Padding(4, 6).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		a.inspectorTabButton(c, iconGit, "git tab", "Git", inspectorGit)
		a.inspectorTabButton(c, iconTerminal, "terminal tab", "终端", inspectorTerminal)
		a.inspectorTabButton(c, iconFile, "files tab", "文件", inspectorFiles)
		ui.Spacer(c)
	})
}

func (a *App) inspectorTabButton(c *ui.Context, ic *ui.SVG, label, tip string, tab inspectorTab) {
	t := c.Theme()
	selected := a.inspector.tab == tab
	color := t.TextMuted
	if selected {
		color = t.Accent
	}
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(color)
	})
	if selected {
		b.Background(t.SurfaceHover)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.selectInspectorTab(tab)
	}
}

// selectInspectorTab switches the open column without reloading a tab
// whose data already follows the current target. The Terminal tab is the
// only one with a live connection, so leaving it stops the stream.
func (a *App) selectInspectorTab(tab inspectorTab) {
	if a.inspector.tab == tab {
		return
	}
	a.inspector.tab = tab
	if tab == inspectorFiles {
		a.ensureFilesLoaded()
	}
	a.syncTerminalPanel()
}
