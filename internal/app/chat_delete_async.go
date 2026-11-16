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
	c := a.chats[idx]
	old := a.detachChatUI(c)
	if old == nil {
		// Nothing to wait for; the dwell alone keeps the row visible.
		st.closed = true
	} else {
		go func() {
			_ = old.Close()
			a.submit(func() { a.finishChatSidecar(id, st) })
		}()
	}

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
		a.startChatOrchestrator(next)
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
// deleting: the next chat that is not itself deleting, else the previous
// one, matching deleteChat's choice among the rows that remain.
func (a *App) liveChatNeighbour(id string) *chatState {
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

// finishChatSidecar marks one delete's background close done and lets the
// removal run now if the dwell has already passed.
func (a *App) finishChatSidecar(id string, st *chatDeleteState) {
	if a.stopping || a.deleting[id] != st {
		return
	}
	st.closed = true
	a.tickDeletingChats(time.Now())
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

// tickDeletingChats finishes every deletion whose sidecar has closed and
// whose row has been visible for the dwell. It runs at the start of every
// frame, on the fallback timer, and when a sidecar reports its close.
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
