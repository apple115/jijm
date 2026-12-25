package app

import "github.com/egoist/mygo/ui"

func (a *App) chatUnreadState(c *chatState) bool {
	if c == nil {
		return false
	}
	if a.chatIsRemote(c) {
		return a.remoteChatUnread(c)
	}
	return a.unread[c.meta.ID]
}

func (a *App) chatUnread(id string) bool {
	return a.chatUnreadState(a.chatByID(id))
}

func (a *App) setChatUnread(id string, unread bool) {
	if id == "" || a.unread[id] == unread {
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
	a.publishUI()
}

func (a *App) markChatUnread(id string) {
	c := a.chatByID(id)
	if c == nil || chatArchived(c) || a.chatIsRemote(c) {
		return
	}
	a.setChatUnread(id, true)
}

func (a *App) clearChatUnread(id string) {
	if id == "" {
		return
	}
	if a.workbenchActivity {
		if a.activityPendingRead == nil {
			a.activityPendingRead = make(map[string]bool)
		}
		a.activityPendingRead[id] = true
		return
	}
	a.clearChatUnreadNow(id)
}

func (a *App) clearChatUnreadNow(id string) {
	if c := a.chatByID(id); c != nil && a.chatIsRemote(c) {
		a.markRemoteChatRead(c)
		return
	}
	a.setChatUnread(id, false)
}

func isExplicitChatReadInput(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputPointerDown, ui.InputText, ui.InputCompose, ui.InputCommand:
		return true
	case ui.InputKeyDown:
		return ev.Key != ui.KeyUnknown && ev.Mods&(ui.Cmd|ui.Alt) == 0
	default:
		return false
	}
}

func (a *App) observeActiveChatInput(ev ui.InputEvent) {
	if !isExplicitChatReadInput(ev) {
		return
	}
	c := a.active()
	if c == nil || !a.chatUnreadState(c) {
		return
	}
	a.clearChatUnread(c.meta.ID)
}
