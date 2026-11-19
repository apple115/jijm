package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// The right column is one inspector with icon tabs. Git keeps its own
// state and bindings (git_panel.go); Terminal attaches the selected run's
// live stream (terminal_panel.go); Files adds a read-only browser for the
// selected run or project (files_panel.go); Browser shows a page in
// mygo's WebView (browser_panel.go); Capabilities manages the active chat's
// Skills and MCP (capability_ui.go); Memory shows the selected project's
// Claude Code memory read-only (project_memory_panel.go); GitHub shows a
// local checkout's pull request, Actions and issue snapshot
// (github_panel.go). The personal Shell has its own popup.
type inspectorTab uint8

const (
	inspectorGit inspectorTab = iota
	inspectorTerminal
	inspectorFiles
	inspectorBrowser
	inspectorComputer
	inspectorCapabilities
	inspectorMemory
	inspectorGitHub
	// inspectorBoard is the bot page's project board. It sits last so
	// Cmd+1 through Cmd+8 keep their tabs; only the bot chat's card shows
	// it in the strip.
	inspectorBoard
)

// inspectorState is the tab the inspector shows. Whether it is open stays on
// gitPanelState.open, because that is also the Git load's lifetime.
type inspectorState struct {
	tab inspectorTab
	// width is the docked column's requested width. The floating card
	// ignores it; a small window only clamps the displayed column.
	width float32
	// docked picks the presentation for every chat: the original column
	// beside the conversation, or the floating card over it. It is a
	// runtime choice and is not written to settings.
	docked bool
}

// chatPanelState is one chat's inspector column. remembered is false until
// the chat has been visited and left, so a chat entered for the first time
// can inherit the project's Git/Files/Memory panel instead.
type chatPanelState struct {
	open       bool
	tab        inspectorTab
	remembered bool
}

// inspectorHostLocalTab reports whether a tab reads this machine's project,
// files or a worker's terminal. Browser, Capabilities, Memory and GitHub are
// local or account-level UI state and stay available while a remote chat is
// active.
func inspectorHostLocalTab(tab inspectorTab) bool {
	switch tab {
	case inspectorGit, inspectorTerminal, inspectorFiles, inspectorComputer:
		return true
	}
	return false
}

// inspectorRemoteReadyTab reports whether tab has a panel that reads the
// chat's host over the live link: Git, Terminal, Files and Computer all do.
// All four host-local tabs now read the link while it is online; admitting
// another one is one case here.
func inspectorRemoteReadyTab(tab inspectorTab) bool {
	switch tab {
	case inspectorGit, inspectorTerminal, inspectorFiles, inspectorComputer:
		return true
	}
	return false
}

// inspectorHostUnavailableFor decides whether tab must decline for chat. A
// remote chat's host-bound tabs are unavailable and name the host; only the
// chat's own status may admit them. The pure form takes that status so the
// view and its tests share one rule.
func inspectorHostUnavailableFor(chat *chatState, tab inspectorTab, localHostID string, health remoteChatHealth) (host string, online bool, blocked bool) {
	if chat == nil || !inspectorHostLocalTab(tab) {
		return "", true, false
	}
	hostID := strings.TrimSpace(chat.meta.HostID)
	if hostID == "" || hostID == localHostID {
		return "", true, false
	}
	host = strings.TrimSpace(chat.meta.Host)
	if host == "" {
		host = hostID
	}
	online = health.Online()
	if online && inspectorRemoteReadyTab(tab) {
		// The tab's remote panel asks the host through the same link.
		return host, true, false
	}
	return host, online, true
}

// inspectorHostUnavailableForActive applies the rule to the active chat with
// the one remote-chat status. A connecting host keeps its tabs closed and
// says so; only an offline host reads 离线.
func (a *App) inspectorHostUnavailableForActive(tab inspectorTab) (string, bool, bool) {
	c := a.active()
	host, online, blocked := inspectorHostUnavailableFor(c, tab, a.localDeviceID(), a.remoteChatHealth())
	if blocked {
		if name := a.remoteChatHostLabel(c); name != "" {
			host = name
		}
	}
	return host, online, blocked
}

// syncHostPanelsForActive refreshes the inspector's host-bound panels. A
// remote chat has no local project or worker to read; any local stream still
// attached is stopped and the panels read the chat's own host over the link.
// The inspector can draw the host-unavailable state instead of those panels,
// so their link bookkeeping runs here as well: a dropped link still clears
// the host's data and a returning one still reloads it once.
func (a *App) syncHostPanelsForActive() {
	a.syncRemoteChatLink()
	if a.chatIsRemote(a.active()) {
		a.stopTerminal()
		if a.computer.mirroring || a.computer.wantID != 0 {
			a.leaveComputerPanel()
		}
		a.syncRemotePanels()
		// The GitHub panel follows the same rule as Git and Files: once it
		// has a target, its link bookkeeping runs whichever tab is shown, so
		// a drop and reconnect behind another tab still reload it. A panel
		// that was never opened has no stale data and starts no host read.
		if a.git.open && (a.inspector.tab == inspectorGitHub || a.github.remote.known) {
			a.syncRemoteGitHubPanel()
		}
		a.syncRemoteComputer()
		// A chat switch leaves the previous watch without a projection, so
		// the Terminal tab must release its old run before the next frame.
		a.syncRemoteLivePanels()
		return
	}
	// A chat that is not remote releases whatever the remote Computer tab
	// still held: its link, decoder and picture belong to the chat that left.
	a.syncRemoteComputer()
	a.syncGitPanel()
	a.syncFilesPanel()
	a.syncTerminalPanel()
}

// inspectorShortcutTabs is the order Cmd+1 through Cmd+8 selects.
var inspectorShortcutTabs = [...]inspectorTab{
	inspectorGit,
	inspectorTerminal,
	inspectorFiles,
	inspectorBrowser,
	inspectorComputer,
	inspectorCapabilities,
	inspectorMemory,
	inspectorGitHub,
}

// registerInspectorShortcuts gives the inspector its window chords:
// Cmd+Shift+I toggles the column, and Cmd+1 through Cmd+8 select a tab and
// open the column when it is closed. The inspector's own view is built
// only while it is open, so the chords ride the chat side's width helper,
// which the window builds every frame. The chords carry Cmd: they never
// type into a field, and text an input method composes keeps its keys.
func (a *App) registerInspectorShortcuts(c *ui.Context) {
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyI, a.toggleGitPanel)
	keys := [...]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8}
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

// inspectorView draws the active panel's content. The floating card calls it
// inside its 252 DIP column; a tester may call it on its own. The panel keeps
// its own header, as every page had before the card.
func (a *App) inspectorView(c *ui.Context) {
	// A tab switch that did not go through selectInspectorTab (a chat
	// link, or the capabilities shortcut) must not leave the Computer tab
	// drawing under another panel. A phone's watch keeps the capture alive;
	// a mirror another chat owns keeps running too.
	if a.inspector.tab != inspectorComputer && (a.computer.mirroring || a.computer.wantID != 0) {
		a.leaveComputerPanel()
	}
	// A remote chat never attaches this machine's worker stream. The frame
	// lifecycle releases one when the chat switches; stop it here too so a
	// tab admitted below can never draw over a stray local stream.
	if a.chatIsRemote(a.active()) {
		a.stopTerminal()
	}
	// Git, Terminal, Files and Computer belong to the chat's host. While the
	// chat's live link is online, all four draw their remote panels; an
	// offline link shows where the chat runs instead.
	if host, _, blocked := a.inspectorHostUnavailableForActive(a.inspector.tab); blocked {
		a.inspectorHostUnavailableView(c, host, a.remoteChatHealth())
		return
	}
	switch a.inspector.tab {
	case inspectorBoard:
		if chat := a.activeBotChat(); chat != nil {
			a.botBoardCard(c, chat)
		}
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
	case inspectorMemory:
		a.projectMemoryPanelView(c)
	case inspectorGitHub:
		a.githubPanelView(c)
	default:
		a.gitPanelHeader(c)
		a.gitPanelBody(c)
	}
}

// railView is one of the four Git page switches the strip keeps on its face.
// The remaining tools follow them on the card.
type railView uint8

const (
	railChanges railView = iota
	railHistory
	railReview
	railFiles
)

// toolRail is the floating tool strip at the thread's top-right corner:
// chevron, the shape switch, the board on the bot page, and every tool. It
// is drawn when the inspector is folded, and also beside the docked column,
// so the person can switch shapes or fold without leaving the conversation.
func (a *App) toolRail(c *ui.Context) {
	t := c.Theme()
	rail := ui.Column(c).Label("tool rail").
		Absolute().Top(toolRailInset).Right(toolRailInset).
		Width(toolRailWidth).Gap(6).Padding(7, 0).AlignItems(ui.Center).
		Background(raisedSurface(t)).BorderWidth(1).BorderColor(t.Border).Radius(12)
	rail.Children(func() { a.toolRailButtons(c) })
}

// toolCard is the floating panel: a compact card whose right edge is the same
// 44 DIP tool strip. It appears only in the floating shape, when the rail's
// shape button has been switched away from the docked column.
func (a *App) toolCard(c *ui.Context) {
	t := c.Theme()
	_, winH := c.Size()
	maxH := max(float32(120), float32(winH)-bandHeight-2*toolRailInset)
	card := ui.Row(c).Label("tool card").
		Absolute().Top(toolRailInset).Right(toolRailInset).
		Width(toolCardWidth).MaxHeight(maxH).Clip().Radius(12).AlignItems(ui.Start).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.06))
	card.Children(func() {
		// A workspace page keeps the design's compact floating card and
		// scrolls inside it. The board instead hugs its strip: the strip is
		// the card's shortest honest height, and the board's own body
		// scrolls inside it.
		height := min(maxH-1, toolCardCompactHeight-1)
		if a.inspector.tab == inspectorBoard && a.activeBotChat() != nil {
			height = min(a.toolRailCardHeight(), maxH-1)
		}
		ui.Column(c).Label("inspector pane").Grow(1).MinWidth(0).MinHeight(0).Height(height).
			Children(func() { a.inspectorView(c) })
		ui.Column(c).Label("tool rail").Width(toolRailWidth).Shrink(0).
			Gap(6).Padding(7, 0).AlignItems(ui.Center).
			BorderWidth(0, 0, 0, 0.5).BorderColor(t.Border).
			Children(func() { a.toolRailButtons(c) })
	})
}

// toolRailButtons is the strip shared by the folded rail and the floating
// card. The chevron opens the last tab or folds the panel; the button under
// it switches between the docked column and the floating card.
func (a *App) toolRailButtons(c *ui.Context) {
	chevron, chevronLabel, chevronTip := iconChevronRight, "rail expand", "打开工具面板"
	if a.git.open {
		chevron, chevronLabel, chevronTip = iconChevronLeft, "rail collapse", "收起工具面板"
	}
	a.railButton(c, chevron, chevronLabel, chevronTip, false, false, func() {
		if a.git.open {
			a.toggleGitPanel()
			return
		}
		a.openInspector()
	})
	if a.inspector.docked {
		a.railButton(c, iconPanelRight, "rail float", "浮动为卡片", false, false,
			func() { a.setInspectorDocked(false) })
	} else {
		a.railButton(c, iconPanelRight, "rail dock", "停靠到右侧栏", false, false,
			func() { a.setInspectorDocked(true) })
	}
	if a.activeBotChat() != nil {
		a.railButton(c, iconBoard, "rail board", "项目看板",
			a.git.open && a.inspector.tab == inspectorBoard, false,
			func() { a.railPickTab(inspectorBoard) })
	}
	a.railButton(c, iconFile, "rail changes", "更改", a.railActive(railChanges), false,
		func() { a.railPickGitView(railChanges) })
	a.railButton(c, iconClock, "rail history", "历史", a.railActive(railHistory), false,
		func() { a.railPickGitView(railHistory) })
	available, tip := a.railReviewAvailability()
	a.railButton(c, iconReview, "rail review", tip, a.railActive(railReview), !available,
		func() { a.railPickGitView(railReview) })
	a.railButton(c, iconFolder, "rail files", "文件", a.railActive(railFiles), false,
		func() { a.railPickGitView(railFiles) })
	// Every tool is on the strip: the set is small enough that hiding half
	// of it behind an overflow costs more than it saves.
	for _, tool := range []struct {
		icon  *ui.SVG
		label string
		tip   string
		tab   inspectorTab
	}{
		{iconTerminal, "rail tool terminal", "终端", inspectorTerminal},
		{iconGlobe, "rail tool browser", "浏览器", inspectorBrowser},
		{iconMonitor, "rail tool computer", "电脑", inspectorComputer},
		{iconTemplate, "rail tool capabilities", "技能与 MCP（当前聊天或项目）", inspectorCapabilities},
		{iconMemory, "rail tool memory", "项目记忆", inspectorMemory},
		{iconGithub, "rail tool github", "GitHub", inspectorGitHub},
	} {
		tip := tool.tip
		if tool.tab == inspectorBrowser {
			if tab := a.browserActiveTab(); tab != nil && tab.err != "" {
				tip = "浏览器（" + tab.err + "）"
			}
		}
		active := a.git.open && a.inspector.tab == tool.tab
		a.railButton(c, tool.icon, tool.label, tip, active, false,
			func() { a.railPickTab(tool.tab) })
	}
}

// railPickTab opens a tool in the card, or folds the card when that tool is
// the one already shown.
func (a *App) railPickTab(tab inspectorTab) {
	if tab == inspectorBoard && a.activeBotChat() == nil {
		return
	}
	if a.git.open && a.inspector.tab == tab {
		a.toggleGitPanel()
		return
	}
	a.showInspectorTab(tab)
}

// railPickGitView is railPickTab for the Git page's four switches: the one
// already shown folds the card, any other selects its view.
func (a *App) railPickGitView(v railView) {
	if a.railActive(v) {
		a.toggleGitPanel()
		return
	}
	switch v {
	case railChanges:
		a.showRailGitView(false)
	case railHistory:
		a.showRailGitView(true)
	case railReview:
		a.showRailReview()
	case railFiles:
		a.showInspectorTab(inspectorFiles)
	}
}

// railButton is one 28 DIP glyph in the 44 DIP rail. The active view gets
// the selected step of paper; an inactive one only washes on hover.
func (a *App) railButton(c *ui.Context, ic *ui.SVG, label, tip string, active, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	color := t.TextMuted
	if active {
		color = t.Text
	}
	b := ui.ButtonBase(c).Width(28).Height(28).Radius(6).Center().
		Label(label).Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(color)
	})
	switch {
	case disabled:
		b.Opacity(0.35)
	case active:
		b.Background(t.SurfacePressed)
	case b.Hovered():
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && !disabled {
		fn()
	}
	return b
}

func (a *App) railActive(v railView) bool {
	if !a.git.open {
		return false
	}
	switch v {
	case railChanges:
		return a.inspector.tab == inspectorGit && !a.git.historyTab && !a.git.review.open
	case railHistory:
		return a.inspector.tab == inspectorGit && a.git.historyTab && !a.git.review.open
	case railReview:
		return a.inspector.tab == inspectorGit && a.git.review.open
	case railFiles:
		return a.inspector.tab == inspectorFiles
	}
	return false
}

// railReviewAvailability is the review button's enabled state and the line
// its tooltip gives when it cannot open.
func (a *App) railReviewAvailability() (bool, string) {
	if !a.gitCanReview() {
		return false, "配对 host 上的仓库在这里无法审查"
	}
	if _, _, ok := a.gitReviewOwner(); !ok {
		return false, "选择项目后可审查"
	}
	return true, "审查当前选择的固定快照"
}

// showRailGitView switches the Git page between changes and history. It
// opens the tool pane when it was closed and leaves review for the page.
func (a *App) showRailGitView(history bool) {
	a.showInspectorTab(inspectorGit)
	a.git.historyTab = history
	if a.git.review.open {
		a.closeGitReview()
	}
}

// showRailReview opens the review page for the current selection. An
// already-open review keeps its scope instead of toggling it.
func (a *App) showRailReview() {
	a.showInspectorTab(inspectorGit)
	if !a.git.review.open {
		a.openGitReview()
	}
}

// inspectorHostUnavailableView is the centered state a host-bound tab
// draws for a remote chat: which host runs the conversation, and the one
// status the chat has. A connecting host never reads as offline.
func (a *App) inspectorHostUnavailableView(c *ui.Context, host string, health remoteChatHealth) {
	t := c.Theme()
	ui.Column(c).FillWidth().FillHeight().Center().Gap(6).
		Label("inspector host unavailable").Children(func() {
		ui.Icon(c, iconMonitor).FontSize(20).TextColor(t.TextMuted).
			Label("remote host panel")
		ui.Text(c, "此会话在 "+host+" 上运行").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		color := t.Warning
		switch {
		case health.Online():
			color = t.Success
		case health.Connecting():
			color = t.TextMuted
		}
		ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(color).Tooltip(health.Tip())
		if !health.Online() && health.Err != "" {
			ui.Text(c, health.Err).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
				MaxWidth(320).Tooltip(health.Err)
		}
	})
}

// inspectorColumn is the docked presentation: the original right-hand
// column, with the tool row at its top and the active page under it. The
// floating card draws the same page without this chrome.
func (a *App) inspectorColumn(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Label("inspector pane").Width(a.inspectorWidth(c)).MinWidth(0).Shrink(0).
		FillHeight().Clip().Background(inspectorSurface(t)).Children(func() {
		a.inspectorTabs(c)
		a.inspectorView(c)
	})
}

// inspectorTabs is the docked column's tool row: every page, the board on
// the bot page, the way back to the floating card, and close. A selected tab
// is tinted and underlined; each keeps its own state while another is shown.
func (a *App) inspectorTabs(c *ui.Context) {
	ui.Row(c).Label("inspector toolbar").Gap(2).Width(a.inspectorWidth(c)).Padding(0, 12).
		Height(inspectorTabBarHeight).Shrink(0).AlignItems(ui.Center).Children(func() {
		if a.activeBotChat() != nil {
			a.inspectorTabButton(c, iconBoard, "board tab", "项目看板", inspectorBoard, false)
		}
		a.inspectorTabButton(c, iconGit, "git tab", "Git 变更", inspectorGit, false)
		a.inspectorTabButton(c, iconTerminal, "terminal tab", "终端", inspectorTerminal, false)
		a.inspectorTabButton(c, iconFolder, "files tab", "文件", inspectorFiles, false)
		browserTip, browserErr := "浏览器", ""
		if tab := a.browserActiveTab(); tab != nil {
			browserErr = tab.err
		}
		if browserErr != "" {
			browserTip += "：" + browserErr
		}
		a.inspectorTabButton(c, iconGlobe, "browser tab", browserTip, inspectorBrowser, browserErr != "")
		a.inspectorTabButton(c, iconMonitor, "computer tab", "电脑", inspectorComputer, false)
		a.inspectorTabButton(c, iconTemplate, "capabilities tab", "技能与 MCP（当前聊天或项目）", inspectorCapabilities, false)
		a.inspectorTabButton(c, iconMemory, "memory tab", "项目记忆", inspectorMemory, false)
		a.inspectorTabButton(c, iconGithub, "github tab", "GitHub", inspectorGitHub, false)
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
		a.leaveComputerPanel()
	}
	a.inspector.tab = tab
	if _, _, blocked := a.inspectorHostUnavailableForActive(tab); blocked {
		// The tab's data lives on that host; starting a local read would
		// show the wrong machine's state.
		a.stopTerminal()
		return
	}
	switch tab {
	case inspectorFiles:
		a.ensureFilesLoaded()
	case inspectorBrowser:
		// The Browser tab follows the chat: bind its own tabs and address.
		a.browserBindChat(a.activeChatID)
	case inspectorComputer:
		a.computerRefresh()
	case inspectorCapabilities:
		// Activation is also the reload: the panel follows the active chat,
		// and a stale skills/mcp subtab choice is kept.
		a.openCapabilities(a.capabilities.tab)
	case inspectorMemory:
		a.ensureProjectMemoryLoaded()
	case inspectorGitHub:
		a.ensureGitHubLoaded()
	}
	a.syncTerminalPanel()
}

// applyChatPanel binds the floating card to the chat that just became
// active. A chat left before remembers its own open state and tab. The bot
// page opens on its board the first time it is entered; another chat
// entered for the first time inherits the card only when it shares the
// leaving chat's project and that chat was showing Git, Files or Memory.
// Anything else starts closed, so one chat's Terminal or Browser does not
// follow another, and a board never follows a chat that has no board.
func (a *App) applyChatPanel(c *chatState, prev *chatState) {
	if c == nil {
		return
	}
	bot := ChatRoleOf(c.meta) == ChatRoleBot
	leavingOpen, leavingTab := a.git.open, a.inspector.tab
	open, tab := false, inspectorGit
	switch {
	case c.panel.remembered:
		open, tab = c.panel.open, c.panel.tab
	case bot:
		open, tab = true, inspectorBoard
	case prev != nil && prev.meta.ID != c.meta.ID && leavingOpen &&
		(leavingTab == inspectorGit || leavingTab == inspectorFiles || leavingTab == inspectorMemory) &&
		prev.meta.ProjectID == c.meta.ProjectID:
		open, tab = true, leavingTab
	}
	if tab == inspectorBoard && !bot {
		open, tab = false, inspectorGit
	}
	// A mirror owned by another chat keeps capturing. Only this panel's
	// drawing belongs to the chat being left.
	if a.computer.ownerChatID != "" && a.computer.ownerChatID != c.meta.ID {
		a.computer.mirroring = false
		a.clearComputerPicture()
	}
	// The address bar is one chat's view of its tab. Clear it here; opening
	// Browser again restores the new chat's tab URL in browserBindChat.
	a.browser.address = ""
	a.browser.boundChatID, a.browser.boundTabID = "", ""
	a.git.open = open
	a.inspector.tab = tab
	if open {
		a.refreshInspectorBinding()
		return
	}
	a.stopTerminal()
	if leavingTab == inspectorCapabilities {
		// Capabilities belongs to the chat even while the column is closed;
		// bind it now so reopening the column shows the new chat's scope.
		a.openCapabilities(a.capabilities.tab)
	}
}

// refreshInspectorBinding re-runs the open tab's activation against the
// chat that just became active. selectInspectorTab returns early when the
// tab did not change, which is exactly the case after a chat switch, so the
// side effects are repeated here directly.
func (a *App) refreshInspectorBinding() {
	if _, _, blocked := a.inspectorHostUnavailableForActive(a.inspector.tab); blocked {
		a.stopTerminal()
		return
	}
	switch a.inspector.tab {
	case inspectorFiles:
		a.ensureFilesLoaded()
	case inspectorComputer:
		a.computerRefresh()
	case inspectorCapabilities:
		a.openCapabilities(a.capabilities.tab)
	case inspectorBrowser:
		// Browser tabs belong to the chat: show that chat's tab and address.
		a.browserBindChat(a.activeChatID)
	case inspectorMemory:
		a.ensureProjectMemoryLoaded()
	case inspectorGitHub:
		a.ensureGitHubLoaded()
	}
	// Exactly what selectInspectorTab does after changing tabs: a panel on
	// another tab stops the previous chat's terminal, and a Terminal panel
	// reattaches for the new chat's selected run.
	a.syncTerminalPanel()
}

// followProjectPanel keeps a Git/Files/Memory column open across an
// explicit project change. Those tabs belong to the project, so the new
// project's target replaces the old one; a chat entered on its own still
// follows applyChatPanel's first-entry rule.
func (a *App) followProjectPanel(wasOpen bool, tab inspectorTab) {
	if !wasOpen || (tab != inspectorGit && tab != inspectorFiles && tab != inspectorMemory) {
		return
	}
	a.git.open = true
	a.inspector.tab = tab
}

// showPanelForChat opens the inspector on the active chat, or records the
// tab on a background chat whose panel should open when it is next visited.
func (a *App) showPanelForChat(chatID string, tab inspectorTab) {
	if chatID == a.activeChatID {
		a.git.open = true
		a.selectInspectorTab(tab)
		return
	}
	if c := a.chatByID(chatID); c != nil {
		c.panel = chatPanelState{open: true, tab: tab, remembered: true}
	}
}

const (
	minChatPaneWidth      float32 = 320
	minInspectorWidth     float32 = 280
	minSidebarWidth       float32 = 140
	inspectorWideWidth    float32 = 480
	inspectorDividerWidth float32 = 6
	inspectorTabBarHeight float32 = 34
)

// openInspector opens the folded panel without changing its tab, so the one
// button lands on whatever page was last shown.
func (a *App) openInspector() {
	if a.git.open {
		return
	}
	a.git.open = true
	if a.inspector.tab == inspectorGit {
		a.loadGit()
		a.loadFiles()
	}
	a.refreshInspectorBinding()
}

// setInspectorDocked picks the inspector's presentation without touching
// open or tab: the same panel moves between the column and the card.
func (a *App) setInspectorDocked(docked bool) {
	if a.inspector.docked == docked {
		return
	}
	a.inspector.docked = docked
	if docked && a.inspector.width <= 0 {
		a.inspector.width = gitPanelWidth
	}
}

// Reserve the chat's controls before sharing the rest with auxiliary panes.
// The docked column needs its own room; the floating card overlays the
// conversation and reserves nothing. Split also writes sidebarWidth when
// dragged, so constrain it each frame.
func (a *App) constrainSidebar(width float32) {
	reserved := minChatPaneWidth + 1
	if a.inspector.docked && a.git.open {
		reserved += minInspectorWidth + inspectorDividerWidth
	}
	limit := max(0, width-reserved)
	a.sidebarWidth = min(max(a.sidebarWidth, min(minSidebarWidth, limit)), limit)
}

func (a *App) inspectorWidth(c *ui.Context) float32 {
	if !a.inspector.docked {
		// The floating card's page is one fixed width; the docked column
		// follows the requested width and the window's limits.
		return toolCardContentWidth
	}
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

// inspectorWide is shared by every tab. Only the docked column can be wide
// enough for a page's two-column layout; the floating card is always 252 DIP
// and keeps the one-column form.
func (a *App) inspectorWide(c *ui.Context) bool {
	return a.inspector.docked && a.inspectorWidth(c) >= inspectorWideWidth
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
	if a.inspector.docked && a.git.open {
		width -= a.inspectorWidth(c) + inspectorDividerWidth
	}
	return max(0, width)
}

// toolCardReserve is the room the expanded card keeps out of the
// conversation, or zero when the card is collapsed or the pane is too narrow
// for both. The thread, the composer and its strips all read this one answer.
func (a *App) toolCardReserve(c *ui.Context) float32 {
	if a.inspector.docked || !a.git.open || a.chatPaneWidth(c) < toolCardMinPane {
		return 0
	}
	return toolCardReserve
}

// chatColumnWidth is the message column's width. The list insets the column
// by chatMessagePadding on both sides, and the composer and its strips share
// that same guide, so their edges line up with the rows above them instead
// of floating a little wider when the pane is narrow. The expanded card's
// reserved room comes out first, and a narrow pane lets the card float over
// the conversation instead.
func (a *App) chatColumnWidth(c *ui.Context) float32 {
	width := a.chatPaneWidth(c) - a.toolCardReserve(c)
	return max(0, min(chatContentWidth, width-2*chatMessagePadding))
}

// chatColumnMargin keeps the composer block on the message column's guide:
// when the card reserves room on the right, the block centers in the space
// left of it instead of in the whole pane.
func (a *App) chatColumnMargin(c *ui.Context, bottom float32) []float32 {
	reserve := a.toolCardReserve(c)
	if reserve <= 0 {
		return []float32{0, ui.Auto, bottom, ui.Auto}
	}
	pane := a.chatPaneWidth(c)
	width := a.chatColumnWidth(c)
	avail := pane - 2*chatMessagePadding - reserve
	left := chatMessagePadding + max(0, (avail-width)/2)
	right := max(0, pane-left-width)
	return []float32{0, right, bottom, left}
}

// toolRailCardHeight is the strip's natural height: the chevron and every
// tool, plus the board row on the bot page. The turn ruler starts under it.
func (a *App) toolRailCardHeight() float32 {
	// Chevron, dock, and the ten tools; the bot page adds its board.
	n := 12
	if a.activeBotChat() != nil {
		n++
	}
	return float32(n)*28 + float32(n-1)*6 + 2*7
}
