package app

import "time"

// chatDeleteState tracks one confirmed chat deletion while its row stays
// on screen. started is when the person confirmed and closed says the old
// sidecar has finished; the row leaves at the later of the two. timer is
// the fallback tick for a window that draws no frames, as with Reduce
// Motion and a static row.
type chatDeleteState struct {
	started time.Time
	closed  bool
	timer   *time.Timer
}

// chatDeleting reports whether a chat's deletion has been confirmed and
// not yet applied to the list.
func (a *App) chatDeleting(id string) bool {
	_, ok := a.deleting[id]
	return ok
}

// beginDeleteChat applies the visible part of a confirmed delete at once:
// the sidecar is detached from the chat and the view moves to a neighbour
// (or a fresh default), so nothing can type into a session being closed.
// The chat itself leaves the list in tickDeletingChats after its sidecar
// closes and the row has stayed for deleteDwell.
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
	// Nothing runs here for this chat, so the dwell alone keeps the row
	// visible while its removal settles.
	st.closed = true

	if a.activeChatID == id {
		next := a.liveChatNeighbour(id)
		created := false
		if next == nil {
			// As deleteChat does when the list empties: a fresh default
			// keeps the composer on a chat that still has a sidecar.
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
			// The new default is real the moment it is selected; it must
			// not wait out a slow sidecar close to be written.
			a.saveChats()
		}
	}
	a.scheduleChatDeleteTick(id, st)
}

// liveChatNeighbour is the chat a person lands on when the active one is
// deleting: the next row in its sidebar group that is not itself
// deleting, else the previous row in that group. The choice stays inside
// the group on purpose: the flat chat list is storage order, not the
// order on screen, so its next entry can be the first chat of an unrelated
// project — deleting a general chat would then switch the whole workbench
// to that project (its selectedProjectID follows the neighbour) for no
// reason the person can see. When the group has no live chat left this
// returns nil and the caller grows a fresh default chat in the deleted
// chat's place instead, as an emptied list already did.
//
// A chat with no sidebar group row (a bot chat, an archived chat, or one
// filtered out of the list) keeps the old flat-list choice.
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

// scheduleChatDeleteTick guarantees a removal even when no frame is coming,
// as with Reduce Motion and a row whose spinner is still.
func (a *App) scheduleChatDeleteTick(id string, st *chatDeleteState) {
	dwell := a.deleteDwell
	if dwell <= 0 {
		// Tests drive the tick themselves.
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

// tickDeletingChats finishes every deletion whose row has been visible for
// the dwell. It runs at the start of every frame and on the fallback timer.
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
	// A chat removed elsewhere (a remote merge, or its project) has no row
	// left to finish; only the pending state remains.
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
