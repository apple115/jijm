package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// workbenchTabKind names what a window tab holds right now. A tab is one
// independent work window: selecting another chat or page changes that
// window, and only the + opens another one.
type workbenchTabKind uint8

const (
	workbenchTabChat workbenchTabKind = iota + 1
	workbenchTabTool
)

type workbenchTab struct {
	kind     workbenchTabKind
	chatID   string
	page     workbenchPage
	settings bool
}

func (a *App) activeWorkbenchTab() (workbenchTab, bool) {
	if a.workbenchActiveTab < 0 || a.workbenchActiveTab >= len(a.workbenchTabs) {
		return workbenchTab{}, false
	}
	return a.workbenchTabs[a.workbenchActiveTab], true
}

// captureActiveWorkbenchTab snapshots the live window into its tab. It reads
// the chat by id on purpose: a snapshot must not move the active selection.
func (a *App) captureActiveWorkbenchTab() workbenchTab {
	tab := workbenchTab{settings: a.settingsOpen}
	if c := a.chatByID(a.activeChatID); c != nil {
		tab.chatID = c.meta.ID
	}
	if a.workbenchPage == pageChat {
		tab.kind = workbenchTabChat
	} else {
		tab.kind = workbenchTabTool
		tab.page = a.workbenchPage
	}
	return tab
}

// initWorkbenchTabs opens the first window for whatever the shell starts on.
func (a *App) initWorkbenchTabs() {
	if a.workbenchTabsInit {
		return
	}
	a.workbenchTabsInit = true
	a.workbenchTabs = []workbenchTab{a.captureActiveWorkbenchTab()}
	a.workbenchActiveTab = 0
	a.workbenchTabsEmpty = false
}

// syncActiveWorkbenchTab keeps the active window's tab current with the
// chat, page and settings it is showing. It never creates or removes tabs.
func (a *App) syncActiveWorkbenchTab() {
	if a.workbenchActiveTab < 0 || a.workbenchActiveTab >= len(a.workbenchTabs) {
		return
	}
	a.workbenchTabs[a.workbenchActiveTab] = a.captureActiveWorkbenchTab()
}

// pruneWorkbenchTabs drops a deleted chat from a window without closing the
// window itself; the window falls back to its page.
func (a *App) pruneWorkbenchTabs() {
	for i, tab := range a.workbenchTabs {
		if tab.chatID == "" || a.chatByID(tab.chatID) != nil {
			continue
		}
		tab.chatID = ""
		a.workbenchTabs[i] = tab
	}
}

// reconcileWorkbenchTab keeps the strip honest when code selected a page or
// a chat directly. It updates the active window's tab; it never opens one.
func (a *App) reconcileWorkbenchTab() {
	a.syncActiveWorkbenchTab()
}

// focusWorkbenchChatTab points the active window at a conversation. The
// window keeps its frame and its other tabs; nothing new opens.
func (a *App) focusWorkbenchChatTab(chatID string) {
	if chatID == "" {
		return
	}
	if _, ok := a.activeWorkbenchTab(); !ok {
		a.initWorkbenchTabs()
	}
	if len(a.workbenchTabs) == 0 {
		return
	}
	tab := &a.workbenchTabs[a.workbenchActiveTab]
	tab.chatID = chatID
	if !tab.settings && tab.kind == workbenchTabChat {
		tab.page = pageChat
		a.applyWorkbenchPage(pageChat)
	}
	a.workbenchTabsEmpty = false
}

// focusWorkbenchToolTab points the active window at one of the tool pages.
func (a *App) focusWorkbenchToolTab(page workbenchPage) {
	if _, ok := a.activeWorkbenchTab(); !ok {
		a.initWorkbenchTabs()
	}
	if len(a.workbenchTabs) == 0 {
		return
	}
	tab := &a.workbenchTabs[a.workbenchActiveTab]
	tab.kind = workbenchTabTool
	tab.page = page
	tab.settings = false
	a.settingsOpen = false
	a.applyWorkbenchPage(page)
	a.workbenchTabsEmpty = false
}

// focusWorkbenchSettings points the active window at Settings. Settings is a
// page inside the window, not a tab of its own.
func (a *App) focusWorkbenchSettings() {
	if _, ok := a.activeWorkbenchTab(); !ok {
		a.initWorkbenchTabs()
	}
	if len(a.workbenchTabs) == 0 {
		return
	}
	a.workbenchTabs[a.workbenchActiveTab].settings = true
}

// newWorkbenchTab opens a new window: a fresh tab with a new conversation.
func (a *App) newWorkbenchTab() {
	a.syncActiveWorkbenchTab()
	a.workbenchTabs = append(a.workbenchTabs, workbenchTab{kind: workbenchTabChat, page: pageChat})
	a.workbenchActiveTab = len(a.workbenchTabs) - 1
	a.workbenchTabsEmpty = false
	a.settingsOpen = false
	a.closeArchive()
	a.workbenchPage = pageChat
	a.newChat()
}

// activateWorkbenchTab makes one window's saved page, chat and settings the
// live ones. It never changes the strip.
func (a *App) activateWorkbenchTab(index int) {
	if index < 0 || index >= len(a.workbenchTabs) {
		return
	}
	a.workbenchActiveTab = index
	tab := a.workbenchTabs[index]
	a.tabActivating = true
	if tab.chatID != "" {
		a.selectChat(tab.chatID)
	}
	if tab.kind == workbenchTabTool {
		a.applyWorkbenchPage(tab.page)
	} else {
		a.applyWorkbenchPage(pageChat)
	}
	a.tabActivating = false
	a.settingsOpen = tab.settings
}

// closeWorkbenchTab closes one window and activates its neighbour. The
// settings page closes with its window, committing its drafts first.
func (a *App) closeWorkbenchTab(index int) {
	if index < 0 || index >= len(a.workbenchTabs) {
		return
	}
	closed := a.workbenchTabs[index]
	if index == a.workbenchActiveTab && a.settingsOpen {
		a.closeSettings()
	}
	if !closed.settings {
		const maxClosedTabHistory = 15
		a.closedWorkbenchTabs = append(a.closedWorkbenchTabs, closed)
		if len(a.closedWorkbenchTabs) > maxClosedTabHistory {
			a.closedWorkbenchTabs = a.closedWorkbenchTabs[len(a.closedWorkbenchTabs)-maxClosedTabHistory:]
		}
	}
	active := a.workbenchActiveTab
	a.workbenchTabs = append(a.workbenchTabs[:index], a.workbenchTabs[index+1:]...)
	if index < active {
		a.workbenchActiveTab = active - 1
		return
	}
	if index > active {
		return
	}
	if len(a.workbenchTabs) == 0 {
		a.workbenchActiveTab = -1
		a.workbenchTabsEmpty = true
		a.settingsOpen = false
		a.workbenchPage = pageChat
		return
	}
	a.workbenchActiveTab = -1
	a.activateWorkbenchTab(min(index, len(a.workbenchTabs)-1))
}

func (a *App) closeActiveWorkbenchTab() {
	if a.workbenchActiveTab < 0 {
		return
	}
	a.closeWorkbenchTab(a.workbenchActiveTab)
}

func (a *App) activateWorkbenchTabNumber(n int) {
	if n < 1 || n > 9 || n > len(a.workbenchTabs) {
		return
	}
	a.activateWorkbenchTab(n - 1)
}

// reopenClosedWorkbenchTab restores the most recently closed tab (Cmd+Shift+T).
func (a *App) reopenClosedWorkbenchTab() {
	for len(a.closedWorkbenchTabs) > 0 {
		n := len(a.closedWorkbenchTabs) - 1
		tab := a.closedWorkbenchTabs[n]
		a.closedWorkbenchTabs = a.closedWorkbenchTabs[:n]
		if tab.kind == workbenchTabChat && tab.chatID != "" && a.chatByID(tab.chatID) == nil {
			continue
		}
		a.workbenchTabsEmpty = false
		a.workbenchTabs = append(a.workbenchTabs, tab)
		a.activateWorkbenchTab(len(a.workbenchTabs) - 1)
		a.publishUI()
		return
	}
}

// cycleWorkbenchTab moves the active tab by delta (-1 or +1) with wrap-around.
func (a *App) cycleWorkbenchTab(delta int) {
	n := len(a.workbenchTabs)
	if n <= 1 {
		return
	}
	cur := a.workbenchActiveTab
	if cur < 0 {
		cur = 0
	}
	next := ((cur+delta)%n + n) % n
	a.activateWorkbenchTab(next)
	a.publishUI()
}

// openChatInWorkbench selects a chat from any page and shows it in the
// active window. Deep links and notification clicks use it.
func (a *App) openChatInWorkbench(chatID string) {
	c := a.chatByID(chatID)
	if c == nil {
		return
	}
	a.selectChat(chatID)
	if ChatRoleOf(c.meta) == ChatRoleBot {
		return
	}
	if tab, ok := a.activeWorkbenchTab(); ok {
		tab.kind = workbenchTabChat
		tab.page = pageChat
		tab.settings = false
		a.workbenchTabs[a.workbenchActiveTab] = tab
	}
	a.settingsOpen = false
	a.applyWorkbenchPage(pageChat)
}

// workbenchTabLabel is the window's title: its conversation, its page, or
// Settings.
func (a *App) workbenchTabLabel(tab workbenchTab) string {
	if tab.settings {
		return "Settings"
	}
	if tab.kind == workbenchTabChat {
		if c := a.chatByID(tab.chatID); c != nil {
			return sidebarChatTitle(c.meta.Title)
		}
		return "Chat"
	}
	switch tab.page {
	case pageBot:
		return "Bot"
	case pageGit:
		return "Git review"
	case pageGitHub:
		return "GitHub"
	case pageTerminal:
		return "Terminal"
	case pageFiles:
		return "Files"
	case pageSchedules:
		return "定时任务"
	default:
		return "Chat"
	}
}

func (a *App) workbenchTabIcon(tab workbenchTab) *ui.SVG {
	if tab.settings {
		return iconGear
	}
	if tab.kind == workbenchTabChat {
		return iconChat
	}
	switch tab.page {
	case pageBot:
		return iconBot
	case pageGit:
		return iconGit
	case pageGitHub:
		return iconGitHub
	case pageTerminal:
		return iconTerminal
	case pageFiles:
		return iconFolder
	case pageSchedules:
		return iconClock
	default:
		return iconChat
	}
}

// workbenchTabAttention reports the one mark a window carries: a red dot for
// the conversation that waits on a person. Running stays inside the page.
func (a *App) workbenchTabAttention(tab workbenchTab) (bool, string) {
	if tab.settings || tab.chatID == "" {
		return false, ""
	}
	c := a.chatByID(tab.chatID)
	if c == nil {
		return false, ""
	}
	return a.chatAttention(c)
}

// workbenchTabMatch feeds the chat list header's filter.
func workbenchTabMatch(query string, c *chatState) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	if c == nil {
		return false
	}
	fields := []string{c.meta.Title, sidebarChatTitle(c.meta.Title), workbenchChatPreview(c)}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}
