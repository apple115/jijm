package app

import "time"

type chatDeleteState struct {
	started time.Time
	closed  bool
	timer   *time.Timer
}

func (a *App) chatDeleting(id string) bool {
	_, ok := a.deleting[id]
	return ok
}

func (a *App) beginDeleteChat(id string) {
	if a.stopping {
		return
	}
	a.dropChatDiagrams(id)
	a.dropChatUIBlocks(id)
	if a.deleting == nil {
		a.deleting = make(map[string]*chatDeleteState)
	}
	if _, ok := a.deleting[id]; ok {
		return
	}
	idx := -1
	for i, c := range a.chats {
		if c.meta.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	st := &chatDeleteState{started: time.Now()}
	a.deleting[id] = st
	a.restoreChatID = ""
	a.detachChatUI(a.chats[idx])

	st.closed = true

	if a.activeChatID == id {
		next := a.liveChatNeighbour(id)
		created := false
		if next == nil {

			next = a.freshChatState(defaultChatTitle(1), a.selectedProjectID)
			a.bindNewChatHost(next, next.meta.ProjectID, "")
			a.chats = append(a.chats, next)
			created = true
		}
		a.activeChatID = ""
		a.loadActiveMirror(next)
		nextID := next.meta.ID
		queueSettings(func(s *settingsState) { s.ActiveChat = nextID })
		a.persistActiveProject()
		a.syncHostPanelsForActive()
		if created {

			a.saveChats()
		}
	}
	a.scheduleChatDeleteTick(id, st)
}

func (a *App) liveChatNeighbour(id string) *chatState {
	for _, group := range a.sidebarProjectGroups() {
		idx := -1
		for i, c := range group.chats {
			if c.meta.ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		for i := idx + 1; i < len(group.chats); i++ {
			if !a.chatDeleting(group.chats[i].meta.ID) {
				return group.chats[i]
			}
		}
		for i := idx - 1; i >= 0; i-- {
			if !a.chatDeleting(group.chats[i].meta.ID) {
				return group.chats[i]
			}
		}
		return nil
	}
	idx := -1
	for i, c := range a.chats {
		if c.meta.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	for i := idx + 1; i < len(a.chats); i++ {
		if !a.chatDeleting(a.chats[i].meta.ID) {
			return a.chats[i]
		}
	}
	for i := idx - 1; i >= 0; i-- {
		if !a.chatDeleting(a.chats[i].meta.ID) {
			return a.chats[i]
		}
	}
	return nil
}

func (a *App) scheduleChatDeleteTick(id string, st *chatDeleteState) {
	dwell := a.deleteDwell
	if dwell <= 0 {

		return
	}
	st.timer = time.AfterFunc(dwell, func() {
		a.submit(func() {
			if a.stopping || a.deleting[id] != st {
				return
			}
			a.tickDeletingChats(time.Now())
		})
	})
}

func stopChatDeleteTimer(st *chatDeleteState) {
	if st != nil && st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
}

func (a *App) tickDeletingChats(now time.Time) {
	if a.stopping || len(a.deleting) == 0 {
		return
	}
	var ready []string
	for _, c := range a.chats {
		st := a.deleting[c.meta.ID]
		if st == nil || !st.closed || now.Sub(st.started) < a.deleteDwell {
			continue
		}
		ready = append(ready, c.meta.ID)
	}

	for id, st := range a.deleting {
		if a.chatByID(id) == nil {
			stopChatDeleteTimer(st)
			delete(a.deleting, id)
		}
	}
	for _, id := range ready {
		st := a.deleting[id]
		if st == nil {
			continue
		}
		stopChatDeleteTimer(st)
		delete(a.deleting, id)
		a.deleteChat(id)
	}
}
