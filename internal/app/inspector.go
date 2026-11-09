package app

import "github.com/egoist/mygo/ui"

// The right column is one inspector with icon tabs. Git keeps its own
// state and bindings (git_panel.go); Terminal attaches the selected run's
// live stream (terminal_panel.go); Files adds a read-only browser for the
// selected run or project (files_panel.go); Browser shows a page in
// mygo's WebView (browser_panel.go); Capabilities manages the active chat's
// Skills and MCP (capability_ui.go). The personal Shell has its own popup.
type inspectorTab uint8

const (
	inspectorGit inspectorTab = iota
	inspectorTerminal
	inspectorFiles
	inspectorBrowser
	inspectorComputer
	inspectorCapabilities
)

// inspectorState is the tab the column shows. Whether the column is open
// stays on gitPanelState.open, because that is also the Git load's
// lifetime.
type inspectorState struct {
	tab   inspectorTab
	width float32 // requested width; a small window only clamps the displayed width
}

// inspectorShortcutTabs is the order Cmd+1 through Cmd+6 selects.
var inspectorShortcutTabs = [...]inspectorTab{
	inspectorGit,
	inspectorTerminal,
	inspectorFiles,
	inspectorBrowser,
	inspectorComputer,
	inspectorCapabilities,
}

// registerInspectorShortcuts gives the inspector its window chords:
// Cmd+Shift+I toggles the column, and Cmd+1 through Cmd+6 select a tab and
// open the column when it is closed. The inspector's own view is built
// only while it is open, so the chords ride the chat side's width helper,
// which the window builds every frame. The chords carry Cmd: they never
// type into a field, and text an input method composes keeps its keys.
func (a *App) registerInspectorShortcuts(c *ui.Context) {
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyI, a.toggleGitPanel)
	keys := [...]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6}
	for i, key := range keys {
		tab := inspectorShortcutTabs[i]
		c.OnWindowShortcut(ui.Cmd, key, func() { a.showInspectorTab(tab) })
	}
}

// showInspectorTab selects a tab, opening the inspector first when it is
// closed. Opening goes through toggleGitPanel, so the Git and Files reads
// start exactly as the toolbar's own open does.
func (a *App) showInspectorTab(tab inspectorTab) {
	if !a.git.open {
		a.toggleGitPanel()
	}
	a.selectInspectorTab(tab)
}

func (a *App) inspectorView(c *ui.Context) {
	// A tab switch that did not go through selectInspectorTab (a chat
	// link, or the capabilities shortcut) must not leave the Computer tab
	// drawing under another panel. A phone's watch keeps the capture alive.
	if a.inspector.tab != inspectorComputer && (a.computer.mirroring || a.computer.wantID != 0) {
		a.hideComputerPanel()
	}
	t := c.Theme()
	ui.Column(c).Label("inspector pane").Width(a.inspectorWidth(c)).MinWidth(0).Shrink(0).FillHeight().Clip().Background(raisedSurface(t)).
		Children(func() {
			switch a.inspector.tab {
			case inspectorTerminal:
				a.terminalPanelView(c)
			case inspectorFiles:
				a.filesPanelView(c)
			case inspectorBrowser:
				a.browserPanelView(c)
			case inspectorComputer:
				a.computerPanelView(c)
			case inspectorCapabilities:
				a.capabilityPanelView(c)
			default:
				a.gitPanelHeader(c)
				a.gitPanelBody(c)
			}
		})
}

// inspectorTabs is the toolbar's inspector zone, over the column it
// controls. A selected tab is tinted and filled; each tab keeps its own
// state while another is shown. The toolbar owns the bottom hairline.
func (a *App) inspectorTabs(c *ui.Context) {
	ui.Row(c).Label("inspector toolbar").Gap(2).Width(a.inspectorWidth(c)).Padding(0, 12).Shrink(0).
		AlignItems(ui.Center).Children(func() {
		a.inspectorTabButton(c, iconGit, "git tab", "Git 变更", inspectorGit, false)
		a.inspectorTabButton(c, iconTerminal, "terminal tab", "终端", inspectorTerminal, false)
		// The folder glyph keeps Files distinct from the capabilities
		// template at 13px, where the two were nearly the same shape.
		a.inspectorTabButton(c, iconFolder, "files tab", "文件", inspectorFiles, false)
		browserTip := "浏览器"
		browserErr := a.browserActiveTab().err
		if browserErr != "" {
			browserTip += "：" + browserErr
		}
		a.inspectorTabButton(c, iconGlobe, "browser tab", browserTip, inspectorBrowser, browserErr != "")
		a.inspectorTabButton(c, iconMonitor, "computer tab", "电脑", inspectorComputer, false)
		a.inspectorTabButton(c, iconTemplate, "capabilities tab", "技能与 MCP（当前聊天或项目）", inspectorCapabilities, false)
		ui.Spacer(c)
		iconButton(c, iconEsc, "close inspector", "关闭检查器", false, a.toggleGitPanel)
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
	b := ui.ButtonBase(c).Width(24).Height(24).Radius(6).Label(label).Tooltip(tip).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(color)
	})
	switch {
	case selected:
		b.Background(t.Accent.Alpha(0.10))
		// The tint alone is easy to miss; a 2px accent underline names the
		// active tab even when the pointer is elsewhere.
		b.BorderWidth(0, 0, 2, 0).BorderColor(t.Accent)
	case b.Hovered():
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.selectInspectorTab(tab)
	}
}

// selectInspectorTab switches the open column without reloading a tab
// whose data already follows the current target. The Terminal tab follows
// a worker, so leaving it stops the stream.
func (a *App) selectInspectorTab(tab inspectorTab) {
	if a.inspector.tab == tab {
		return
	}
	if a.inspector.tab == inspectorBrowser {
		a.cancelBrowserPick()
	}
	if a.inspector.tab == inspectorComputer {
		a.hideComputerPanel()
	}
	a.inspector.tab = tab
	switch tab {
	case inspectorFiles:
		a.ensureFilesLoaded()
	case inspectorComputer:
		a.computerRefresh()
	case inspectorCapabilities:
		// Activation is also the reload: the panel follows the active chat,
		// and a stale skills/mcp subtab choice is kept.
		a.openCapabilities(a.capabilities.tab)
	}
	a.syncTerminalPanel()
}

const (
	minChatPaneWidth      float32 = 320
	minInspectorWidth     float32 = 280
	minSidebarWidth       float32 = 140
	inspectorWideWidth    float32 = 480
	inspectorDividerWidth float32 = 6
)

// Reserve the chat's controls before sharing the rest with auxiliary panes.
// Split also writes sidebarWidth when dragged, so constrain it each frame.
func (a *App) constrainSidebar(width float32) {
	reserved := minChatPaneWidth + 1
	if a.git.open {
		reserved += minInspectorWidth + inspectorDividerWidth
	}
	limit := max(0, width-reserved)
	a.sidebarWidth = min(max(a.sidebarWidth, min(minSidebarWidth, limit)), limit)
}

func (a *App) inspectorWidth(c *ui.Context) float32 {
	width, _ := c.Size()
	return a.fitInspectorWidth(width, a.inspector.width)
}

func (a *App) fitInspectorWidth(window, requested float32) float32 {
	limit := max(0, min(window*0.6, window-a.sidebarWidth-1-inspectorDividerWidth-minChatPaneWidth))
	if requested <= 0 {
		requested = gitPanelWidth
	}
	return min(max(requested, minInspectorWidth), limit)
}

// inspectorWide is shared by every tab and uses the constrained, displayed width.
func (a *App) inspectorWide(c *ui.Context) bool {
	return a.inspectorWidth(c) >= inspectorWideWidth
}

func (a *App) inspectorDivider(c *ui.Context) {
	t := c.Theme()
	d := ui.Box(c).Label("resize inspector").Width(inspectorDividerWidth).Shrink(0).FillHeight().
		Cursor(ui.CursorResizeEW).Focusable().Tooltip("拖动调整检查器宽度；左右方向键微调")
	dx, _, held := d.Dragged()
	width, _ := c.Size()
	current := a.inspectorWidth(c)
	if held {
		d.Focus()
		if dx != 0 {
			a.inspector.width = a.fitInspectorWidth(width, current-dx)
		}
	}
	if d.Shortcut(0, ui.KeyLeft) {
		a.inspector.width = a.fitInspectorWidth(width, current+10)
	}
	if d.Shortcut(0, ui.KeyRight) {
		a.inspector.width = a.fitInspectorWidth(width, current-10)
	}
	color := t.Border
	if held || d.Hovered() {
		color = t.Accent
	}
	d.Background(t.Surface).Center().Children(func() {
		hairline(c, color, true)
	})
}

func (a *App) chatPaneWidth(c *ui.Context) float32 {
	// The chat side is built whether the inspector shows or not, so its
	// width helper is where the inspector's window chords stay live.
	a.registerInspectorShortcuts(c)
	width, _ := c.Size()
	width -= a.sidebarWidth + 1
	if a.git.open {
		width -= a.inspectorWidth(c) + inspectorDividerWidth
	}
	return max(0, width)
}

// chatColumnWidth is the message column's width. The list insets the column
// by chatMessagePadding on both sides, and the composer and its strips share
// that same guide, so their edges line up with the rows above them instead
// of floating a little wider when the pane is narrow.
func (a *App) chatColumnWidth(c *ui.Context) float32 {
	return max(0, min(chatContentWidth, a.chatPaneWidth(c)-2*chatMessagePadding))
}
