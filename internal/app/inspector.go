package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// The right column is one inspector with icon tabs. Git keeps its own
// state and bindings (git_panel.go); Terminal attaches the selected run's
// live stream (terminal_panel.go); Files adds a read-only browser for the
// selected run or project (files_panel.go); Memory shows the selected project's
// Claude Code memory read-only (project_memory_panel.go); GitHub shows a
// local checkout's pull request, Actions and issue snapshot
// (github_panel.go). The personal Shell has its own popup.
type inspectorTab uint8

const (
	inspectorGit inspectorTab = iota
	inspectorTerminal
	inspectorFiles
	inspectorMemory
	inspectorGitHub
	// inspectorBoard is the bot page's project board. It sits last so
	// Cmd+1 through Cmd+5 keep their tabs; only the bot chat's card shows
	// it in the strip.
	inspectorBoard
	inspectorSSHResources
)

// inspectorState is the tab the inspector shows. Whether it is open stays on
// gitPanelState.open, because that is also the Git load's lifetime.
type inspectorState struct {
	tab inspectorTab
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
// files or a worker's terminal. Memory and GitHub are local or account-level
// UI state and stay available while a remote chat is active.
func inspectorHostLocalTab(tab inspectorTab) bool {
	switch tab {
	case inspectorGit, inspectorTerminal, inspectorFiles:
		return true
	}
	return false
}

// inspectorRemoteReadyTab reports whether tab has a panel that reads the
// chat's host over the live link: Git, Terminal and Files all do.
func inspectorRemoteReadyTab(tab inspectorTab) bool {
	switch tab {
	case inspectorGit, inspectorTerminal, inspectorFiles:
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
		a.syncRemotePanels()
		// The GitHub panel follows the same rule as Git and Files: once it
		// has a target, its link bookkeeping runs whichever tab is shown, so
		// a drop and reconnect behind another tab still reload it. A panel
		// that was never opened has no stale data and starts no host read.
		if a.git.open && (a.inspector.tab == inspectorGitHub || a.github.remote.known) {
			a.syncRemoteGitHubPanel()
		}
		// A chat switch leaves the previous watch without a projection, so
		// the Terminal tab must release its old run before the next frame.
		a.syncRemoteLivePanels()
		return
	}
	a.syncGitPanel()
	a.syncFilesPanel()
	a.syncTerminalPanel()
}

func (a *App) showInspectorTab(tab inspectorTab) {
	if !a.git.open {
		a.toggleGitPanel()
	}
	a.selectInspectorTab(tab)
}
func (a *App) selectInspectorTab(tab inspectorTab) {
	if a.inspector.tab == tab {
		return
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
	case inspectorMemory:
		a.ensureProjectMemoryLoaded()
	case inspectorGitHub:
		a.ensureGitHubLoaded()
	}
	a.syncTerminalPanel()
}

// applyChatPanel binds the inspector to the chat that just became active. A
// chat left before remembers its own open state and tab. The bot page opens
// on its board the first time it is entered; another chat entered for the
// first time inherits the panel only when it shares the leaving chat's
// project and that chat was showing Git, Files or Memory. Anything else
// starts closed, so one chat's Terminal or Browser does not follow another,
// and a board never follows a chat that has no board.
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
	a.git.open = open
	a.inspector.tab = tab
	if open {
		a.refreshInspectorBinding()
		return
	}
	a.stopTerminal()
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

const inspectorWideWidth float32 = 480

// inspectorWidth is the width of the workbench page a panel draws in.
func (a *App) inspectorWidth(c *ui.Context) float32 {
	return a.chatPaneWidth(c)
}

// inspectorWide is shared by every tab: a wide column gets a page's
// two-column layout.
func (a *App) inspectorWide(c *ui.Context) bool {
	return a.inspectorWidth(c) >= inspectorWideWidth
}

func (a *App) chatPaneWidth(c *ui.Context) float32 {
	width, _ := c.Size()
	width -= workbenchSurfaceInset
	if !a.sidebarCollapsed {
		width -= workbenchRailWidth
	}
	if a.workbenchPage == pageChat {
		width -= workbenchChatListWidth
	}
	if a.workbenchPage == pageBot && !a.botMemoryVisible(a.activeBotChat()) {
		width -= workbenchBotBoardWidth
	}
	return max(0, width)
}

// chatColumnWidth is the message column's width. The list insets the column
// by chatMessagePadding on both sides, and the composer and its strips share
// that same guide, so their edges line up with the rows above them.
func (a *App) chatColumnWidth(c *ui.Context) float32 {
	// The conversation uses the room it has, left-aligned: the fixed memo
	// The conversation uses the room it has, left-aligned: the fixed memo
	// width left the page half empty and the thread centered with it. The
	// thread keeps its own room for the tool rail; the composer under it
	// may run wider, where the rail never reaches.
	return max(0, a.chatPaneWidth(c)-2*jui.ChatMessagePadding)
}

// chatColumnMargin keeps the composer block on the message column's guide.
func (a *App) chatColumnMargin(c *ui.Context, bottom float32) []float32 {
	// The column fills the pane left of the inspector's room, so its one
	// inset is the same on both sides; nothing centers it any more.
	pane := a.chatPaneWidth(c)
	width := a.chatColumnWidth(c)
	left := jui.ChatMessagePadding
	right := max(0, pane-left-width)
	return []float32{0, right, bottom, left}
}
