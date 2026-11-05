package app

import "github.com/egoist/mygo/ui"

// The right column is one inspector with icon tabs. Git keeps its own
// state and bindings (git_panel.go); Terminal attaches the selected run's
// live stream (terminal_panel.go); Files adds a read-only browser for the
// selected run or project (files_panel.go); Browser shows a page in
// mygo's WebView (browser_panel.go); Shell is the person's own terminal
// on the same target (shell.go).
type inspectorTab uint8

const (
	inspectorGit inspectorTab = iota
	inspectorTerminal
	inspectorFiles
	inspectorBrowser
	inspectorShell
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
		case inspectorBrowser:
			a.browserPanelView(c)
		case inspectorShell:
			a.shellPanelView(c)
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
		a.inspectorTabButton(c, iconGit, "git tab", "Git", inspectorGit, false)
		a.inspectorTabButton(c, iconTerminal, "terminal tab", "终端", inspectorTerminal, false)
		a.inspectorTabButton(c, iconFile, "files tab", "文件", inspectorFiles, false)
		browserTip := "浏览器"
		if a.browser.err != "" {
			browserTip += " · " + a.browser.err
		}
		a.inspectorTabButton(c, iconGlobe, "browser tab", browserTip, inspectorBrowser, a.browser.err != "")
		a.inspectorTabButton(c, iconPrompt, "shell tab", "Shell（自己的终端）", inspectorShell, false)
		ui.Spacer(c)
	})
}

func (a *App) inspectorTabButton(c *ui.Context, ic *ui.SVG, label, tip string, tab inspectorTab, alert bool) {
	t := c.Theme()
	selected := a.inspector.tab == tab
	color := t.TextMuted
	switch {
	case selected:
		color = t.Accent
	case alert:
		color = t.Danger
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
// whose data already follows the current target. The Terminal tab follows
// a worker, so leaving it stops the stream. The Shell tab is the
// person's own process and keeps running; it starts on first open.
func (a *App) selectInspectorTab(tab inspectorTab) {
	if a.inspector.tab == tab {
		// Clicking the tab already shown means to go back to typing
		// there, as the click left the keyboard on the button.
		if tab == inspectorShell {
			a.focusShellPanel()
		}
		return
	}
	a.inspector.tab = tab
	if tab == inspectorFiles {
		a.ensureFilesLoaded()
	}
	if tab == inspectorShell {
		a.focusShellPanel()
		a.ensureShell()
	}
	a.syncTerminalPanel()
}
