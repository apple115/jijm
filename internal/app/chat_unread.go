package app

import "github.com/egoist/mygo/ui"

func (a *App) chatUnread(id string) bool {
	if c := a.chatByID(id); c != nil && a.chatIsRemote(c) {
		return a.remoteChatUnread(c)
	}
	return a.unread[id]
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
}

// markChatUnread marks a local host-owned chat unread when a turn finishes.
// A chat hanging open in the foreground still gets its update mark so an
// unattended window never swallows unread state; only an explicit user
// interaction clears it.
func (a *App) markChatUnread(id string) {
	c := a.chatByID(id)
	if c == nil || chatArchived(c) || a.chatIsRemote(c) {
		return
	}
	a.setChatUnread(id, true)
}

// clearChatUnread marks a chat read. While the Activity inbox is open the
// mark is deferred (see setWorkbenchActivity): the person is still looking
// at that list, and clearing the unread flag there would move the row out
// from under them. flushActivityPendingRead applies the deferred marks
// when the inbox closes.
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
	if c == nil || !a.chatUnread(c.meta.ID) {
		return
	}
	a.clearChatUnread(c.meta.ID)
}
