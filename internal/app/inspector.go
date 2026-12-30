package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type inspectorTab uint8

const (
	inspectorGit inspectorTab = iota
	inspectorTerminal
	inspectorFiles
	inspectorMemory
	inspectorGitHub

	inspectorBoard
	inspectorSSHResources

	inspectorAgentChanges
	inspectorPaper
)

type inspectorState struct {
	tab        inspectorTab
	toolsWidth *ui.Signal[float32]
}

type chatPanelState struct {
	open       bool
	tab        inspectorTab
	remembered bool
}

func inspectorHostLocalTab(tab inspectorTab) bool {
	switch tab {
	case inspectorGit, inspectorTerminal, inspectorFiles:
		return true
	}
	return false
}

func inspectorRemoteReadyTab(tab inspectorTab) bool {
	switch tab {
	case inspectorGit, inspectorTerminal, inspectorFiles:
		return true
	}
	return false
}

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

		return host, true, false
	}
	return host, online, true
}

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

func (a *App) syncHostPanelsForActive() {
	a.syncRemoteChatLink()
	if a.chatIsRemote(a.active()) {
		a.syncRemotePanels()
		if a.git.open && (a.inspector.tab == inspectorGitHub || a.github.remote.known) {
			a.syncRemoteGitHubPanel()
		}
		return
	}
	a.syncObservedWorkspace()
	a.syncWorkspaceAutoBind()
	a.syncGitPanel()
	a.syncFilesPanel()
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
		return
	}
	switch tab {
	case inspectorFiles:
		a.ensureFilesLoaded()
	case inspectorAgentChanges:
		a.loadAgentChangeFiles()
	case inspectorPaper:
		a.ensurePaperLoaded()
	case inspectorMemory:
		a.ensureProjectMemoryLoaded()
	case inspectorGitHub:
		a.ensureGitHubLoaded()
	}
}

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
}

func (a *App) refreshInspectorBinding() {
	if _, _, blocked := a.inspectorHostUnavailableForActive(a.inspector.tab); blocked {
		return
	}
	switch a.inspector.tab {
	case inspectorFiles:
		a.ensureFilesLoaded()
	case inspectorAgentChanges:
		a.loadAgentChangeFiles()
	case inspectorPaper:
		a.ensurePaperLoaded()
	case inspectorMemory:
		a.ensureProjectMemoryLoaded()
	case inspectorGitHub:
		a.ensureGitHubLoaded()
	}
}

func (a *App) followProjectPanel(wasOpen bool, tab inspectorTab) {
	if !wasOpen || (tab != inspectorGit && tab != inspectorFiles && tab != inspectorMemory) {
		return
	}
	a.git.open = true
	a.inspector.tab = tab
}

const inspectorWideWidth float32 = 480

func (a *App) inspectorWidth() float32 {
	return a.chatPaneWidth()
}

func (a *App) inspectorWide() bool {
	return a.inspectorWidth() >= inspectorWideWidth
}

func (a *App) chatPaneWidth() float32 {
	c := a.uiCtx
	if c == nil {
		c = ui.Current()
	}
	return a.chatPaneWidthAt(c)
}

func chatSidePaddingFor(paneW float32) float32 {
	switch {
	case paneW < 520:
		return 12
	case paneW < 720:
		return 20
	default:
		return chatSidePadding
	}
}

func (a *App) chatPaneWidthAt(c *ui.Context) float32 {
	width := c.Size().Get().Width
	if a.mobileMode {
		if a.mobileUI.sketchOpen || a.mobileUI.activeMod == mobileModSketch {
			if width < 980 {
				return min(float32(400), max(260, width-24))
			}
			if a.paper.ipadFocus {
				return max(200, width)
			}
			return max(200, a.mobilePaperChatWidth(width))
		}
		if width >= mobileWideBreakpoint {
			if a.mobileUI.ipadSidebarOpen {
				width -= mobileIPadSidebarWidthFor(width)
			}
			if a.mobileUI.ipadShowTools && a.mobileUI.activeMod == mobileModChat && c.Size().Get().Width >= 1000 {
				width -= mobileIPadToolsWidthFor(c.Size().Get().Width)
			}
		}
		return max(200, width)
	}
	if a.chatDeskVisible() {
		room := a.deskCardWidth(width)
		if a.deskToolsDockedVisible(width) {
			room -= a.effectiveToolsWidth(a.inspector.toolsWidth.Get(), room) + cardGap
		}
		return max(0, room-1)
	}
	width -= workbenchPageInset + 1
	if !a.historyHidden(c.Size().Get().Width) {
		width -= workbenchRailWidth
	}
	return max(0, width)
}

func (a *App) chatColumnWidth() float32 {
	paneW := a.chatPaneWidth()
	if a.mobileMode && paneW < mobileWideBreakpoint {
		return max(0, paneW-24)
	}
	if chat := a.activeBotChat(); chat != nil && !a.botMemoryVisible(chat) {
		return max(0, paneW-2*jui.ChatMessagePadding)
	}
	return max(0, min(jui.ChatContentWidth, paneW-2*chatSidePaddingFor(paneW)))
}

func (a *App) chatColumnMargin(bottom float32) []float32 {
	if chat := a.activeBotChat(); chat != nil && !a.botMemoryVisible(chat) {
		return []float32{0, jui.ChatMessagePadding, bottom, jui.ChatMessagePadding}
	}
	return []float32{0, 0, bottom, 0}
}
