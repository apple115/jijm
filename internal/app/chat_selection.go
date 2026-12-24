package app

func (a *App) runMatchesActiveChat(r Run) bool {
	if r.ChatID != "" && r.ChatID == a.activeChatID {
		return true
	}
	if p, ok := a.chatProject(); ok {
		return MatchRun(p, r)
	}
	if c := a.active(); c != nil && c.meta.ProjectID != "" {
		return r.Project == c.meta.ProjectID
	}
	return r.ChatID == "" && r.Project == ""
}

func (a *App) syncChatSelection() {
	if r, ok := a.selected(); !ok || !a.runMatchesActiveChat(r) {
		a.selectedRun = ""
		a.selectedIdx = -1
	}
	if r, ok := a.runByID(a.pendingSelect); !ok || !a.runMatchesActiveChat(r) {
		a.pendingSelect = ""
		a.restoringSelection = false
	}
}
