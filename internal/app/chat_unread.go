package app

func (a *App) chatUnread(id string) bool {
	return a.unread[id]
}

func (a *App) setChatUnread(id string, unread bool) {
	if id == "" || a.chatUnread(id) == unread {
		return
	}
	if unread {
		if a.unread == nil {
			a.unread = make(map[string]bool)
		}
		a.unread[id] = true
	} else {
		delete(a.unread, id)
	}
	next := make(map[string]bool, len(a.unread))
	for key := range a.unread {
		next[key] = true
	}
	queueSettings(func(s *settingsState) { s.UnreadChats = next })
}

func (a *App) markChatUnread(id string) {
	c := a.chatByID(id)
	if c == nil || chatArchived(c) || a.chatReadNow(id) {
		return
	}
	a.setChatUnread(id, true)
}

func (a *App) clearChatUnread(id string) {
	a.setChatUnread(id, false)
}

func (a *App) chatReadNow(id string) bool {
	if id == "" || id != a.activeChatID || !a.windowInFront() {
		return false
	}
	return !a.workbenchShell || a.workbenchPage == pageChat
}

func (a *App) clearVisibleChatUnread() {
	if c := a.active(); c != nil && a.chatReadNow(c.meta.ID) {
		a.clearChatUnread(c.meta.ID)
	}
}
