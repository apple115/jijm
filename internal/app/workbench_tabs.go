package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// workbenchTabKind names what an open tab holds. A chat tab owns one
// conversation, a tool tab one of the singleton work pages, and the settings
// tab the settings surface.
type workbenchTabKind uint8

const (
	workbenchTabChat workbenchTabKind = iota + 1
	workbenchTabTool
	workbenchTabSettings
)

type workbenchTab struct {
	kind   workbenchTabKind
	chatID string
	page   workbenchPage
}

var settingsWorkbenchTab = workbenchTab{kind: workbenchTabSettings}

func chatWorkbenchTab(id string) workbenchTab {
	return workbenchTab{kind: workbenchTabChat, chatID: id}
}

func toolWorkbenchTab(page workbenchPage) workbenchTab {
	return workbenchTab{kind: workbenchTabTool, page: page}
}

func (a *App) workbenchTabIndex(tab workbenchTab) int {
	for i, open := range a.workbenchTabs {
		if open == tab {
			return i
		}
	}
	return -1
}

func (a *App) activeWorkbenchTab() (workbenchTab, bool) {
	if a.workbenchActiveTab < 0 || a.workbenchActiveTab >= len(a.workbenchTabs) {
		return workbenchTab{}, false
	}
	return a.workbenchTabs[a.workbenchActiveTab], true
}

// initWorkbenchTabs opens the first tab for whatever page the shell starts
// on. It runs once; closing every tab later leaves the page empty instead of
// reopening one.
func (a *App) initWorkbenchTabs() {
	if a.workbenchTabsInit {
		return
	}
	var tab workbenchTab
	switch {
	case a.settingsOpen:
		tab = settingsWorkbenchTab
	case a.workbenchPage == pageChat && a.active() != nil &&
		ChatRoleOf(a.active().meta) != ChatRoleBot:
		tab = chatWorkbenchTab(a.active().meta.ID)
	case a.workbenchPage != pageChat:
		tab = toolWorkbenchTab(a.workbenchPage)
	default:
		// No conversation has loaded yet; a later frame tries again.
		return
	}
	a.workbenchTabsInit = true
	a.workbenchTabs = []workbenchTab{tab}
	a.workbenchActiveTab = 0
	a.workbenchTabsEmpty = false
}

// pruneWorkbenchTabs drops chat tabs whose conversation is gone. A deleted
// chat must not leave a tab that can only show the empty page.
func (a *App) pruneWorkbenchTabs() {
	if len(a.workbenchTabs) == 0 {
		return
	}
	kept := make([]workbenchTab, 0, len(a.workbenchTabs))
	active := -1
	for i, tab := range a.workbenchTabs {
		if tab.kind == workbenchTabChat && a.chatByID(tab.chatID) == nil {
			continue
		}
		if i == a.workbenchActiveTab {
			active = len(kept)
		}
		kept = append(kept, tab)
	}
	if len(kept) == len(a.workbenchTabs) {
		return
	}
	a.workbenchTabs = kept
	if active >= 0 {
		a.workbenchActiveTab = active
	} else if len(kept) > 0 {
		a.workbenchActiveTab = min(a.workbenchActiveTab, len(kept)-1)
	} else {
		a.workbenchActiveTab = -1
		a.workbenchTabsEmpty = false
	}
}

// reconcileWorkbenchTab keeps the tab strip honest when code selected a page
// directly (a deep link, a test, a keyboard shortcut): the tab for that page
// becomes active, or is created. It never runs after the last tab closed.
func (a *App) reconcileWorkbenchTab() {
	if a.settingsOpen || a.archive.open || a.workbenchTabsEmpty {
		return
	}
	if tab, ok := a.activeWorkbenchTab(); ok {
		switch tab.kind {
		case workbenchTabChat:
			if a.workbenchPage == pageChat && tab.chatID == a.activeChatID {
				return
			}
		case workbenchTabTool:
			if a.workbenchPage == tab.page {
				return
			}
		case workbenchTabSettings:
			return
		}
	}
	if a.workbenchPage == pageChat {
		if c := a.active(); c != nil && ChatRoleOf(c.meta) != ChatRoleBot {
			a.focusWorkbenchChatTab(c.meta.ID)
		}
		return
	}
	a.focusWorkbenchToolTab(a.workbenchPage)
}

// focusWorkbenchChatTab activates the chat's tab, opening one after the last
// tab when the chat is not open yet.
func (a *App) focusWorkbenchChatTab(chatID string) {
	if chatID == "" {
		return
	}
	tab := chatWorkbenchTab(chatID)
	index := a.workbenchTabIndex(tab)
	if index < 0 {
		a.workbenchTabs = append(a.workbenchTabs, tab)
		index = len(a.workbenchTabs) - 1
		a.workbenchTabsEmpty = false
	}
	if index == a.workbenchActiveTab {
		return
	}
	a.activateWorkbenchTab(index)
}

// focusWorkbenchToolTab activates the singleton tab for a tool page.
func (a *App) focusWorkbenchToolTab(page workbenchPage) {
	tab := toolWorkbenchTab(page)
	index := a.workbenchTabIndex(tab)
	if index < 0 {
		a.workbenchTabs = append(a.workbenchTabs, tab)
		index = len(a.workbenchTabs) - 1
		a.workbenchTabsEmpty = false
	}
	if index == a.workbenchActiveTab {
		a.applyWorkbenchPage(page)
		return
	}
	a.activateWorkbenchTab(index)
}

// openSettingsWorkbenchTab focuses the singleton Settings tab, creating it
// after the current tab and remembering where Back should return.
func (a *App) openSettingsWorkbenchTab() {
	if tab, ok := a.activeWorkbenchTab(); ok && tab != settingsWorkbenchTab {
		a.settingsReturnTab, a.settingsHasReturn = tab, true
	}
	index := a.workbenchTabIndex(settingsWorkbenchTab)
	if index < 0 {
		a.workbenchTabs = append(a.workbenchTabs, settingsWorkbenchTab)
		index = len(a.workbenchTabs) - 1
		a.workbenchTabsEmpty = false
	}
	a.activateWorkbenchTab(index)
}

// activateWorkbenchTab makes one tab's page the page shown. A chat tab also
// selects its conversation, with tab focus suppressed so the selection cannot
// bounce back into another tab.
func (a *App) activateWorkbenchTab(index int) {
	if index < 0 || index >= len(a.workbenchTabs) {
		return
	}
	a.workbenchActiveTab = index
	tab := a.workbenchTabs[index]
	switch tab.kind {
	case workbenchTabChat:
		a.settingsOpen = false
		a.tabActivating = true
		a.selectChat(tab.chatID)
		a.tabActivating = false
		a.applyWorkbenchPage(pageChat)
	case workbenchTabTool:
		a.settingsOpen = false
		a.applyWorkbenchPage(tab.page)
	case workbenchTabSettings:
		a.settingsOpen = true
	}
}

// closeWorkbenchTab closes one tab. Closing the active tab activates its
// neighbour; closing the last one leaves the page empty. The settings tab
// first commits its drafts, and an invalid draft keeps it open.
func (a *App) closeWorkbenchTab(index int) {
	if index < 0 || index >= len(a.workbenchTabs) {
		return
	}
	if a.workbenchTabs[index].kind == workbenchTabSettings {
		a.closeSettings()
		return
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

// closeActiveWorkbenchTab is Cmd+W: the active tab closes, or nothing happens
// when no tab is open.
func (a *App) closeActiveWorkbenchTab() {
	if a.workbenchActiveTab < 0 {
		return
	}
	a.closeWorkbenchTab(a.workbenchActiveTab)
}

// activateWorkbenchTabNumber is Cmd+1–9: one-based position in the strip.
func (a *App) activateWorkbenchTabNumber(n int) {
	if n < 1 || n > 9 {
		return
	}
	if n > len(a.workbenchTabs) {
		return
	}
	a.activateWorkbenchTab(n - 1)
}

// returnFromSettings activates the tab Settings replaced, or the last tab
// when that one is gone.
func (a *App) returnFromSettings() {
	if a.settingsHasReturn {
		if index := a.workbenchTabIndex(a.settingsReturnTab); index >= 0 {
			a.settingsHasReturn = false
			a.activateWorkbenchTab(index)
			return
		}
	}
	a.settingsHasReturn = false
	if len(a.workbenchTabs) == 0 {
		if c := a.active(); c != nil && ChatRoleOf(c.meta) != ChatRoleBot {
			a.workbenchTabsEmpty = false
			a.focusWorkbenchChatTab(c.meta.ID)
			return
		}
		a.workbenchActiveTab = -1
		a.settingsOpen = false
		a.workbenchTabsEmpty = true
		a.workbenchPage = pageChat
		return
	}
	index := min(max(a.workbenchActiveTab, 0), len(a.workbenchTabs)-1)
	a.workbenchActiveTab = -1
	a.activateWorkbenchTab(index)
}

// workbenchFollowsChatSelection reports whether selecting a conversation
// should change the active tab: true on the Chat page, the Settings page and
// an empty strip, false while a tool page is in front.
func (a *App) workbenchFollowsChatSelection() bool {
	tab, ok := a.activeWorkbenchTab()
	if !ok {
		return true
	}
	return tab.kind == workbenchTabChat || tab.kind == workbenchTabSettings
}

// openChatInWorkbench selects a chat and brings its tab to the front from
// any page. Deep links and notification clicks use it.
func (a *App) openChatInWorkbench(chatID string) {
	c := a.chatByID(chatID)
	if c == nil {
		return
	}
	a.selectChat(chatID)
	if ChatRoleOf(c.meta) == ChatRoleBot {
		a.focusWorkbenchToolTab(pageBot)
		return
	}
	a.focusWorkbenchChatTab(chatID)
}

// workbenchTabLabel is the tab's title: a conversation's own title, or the
// tool page's name in the shell's vocabulary.
func (a *App) workbenchTabLabel(tab workbenchTab) string {
	switch tab.kind {
	case workbenchTabChat:
		if c := a.chatByID(tab.chatID); c != nil {
			return sidebarChatTitle(c.meta.Title)
		}
		return "Chat"
	case workbenchTabSettings:
		return "Settings"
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
	default:
		return "Chat"
	}
}

func (a *App) workbenchTabIcon(tab workbenchTab) *ui.SVG {
	switch tab.kind {
	case workbenchTabChat:
		return iconChat
	case workbenchTabSettings:
		return iconGear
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
	default:
		return iconChat
	}
}

// workbenchTabAttention reports the one mark a tab carries: a red dot for a
// conversation that waits on a person. A running chat keeps its green state
// inside its page, never on the tab.
func (a *App) workbenchTabAttention(tab workbenchTab) (bool, string) {
	if tab.kind != workbenchTabChat {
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
