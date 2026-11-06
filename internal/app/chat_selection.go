package app

// Chat ownership or a matching project keeps a worker useful after a switch.
// Unlabelled workers remain available to projectless legacy conversations.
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

// A view switch releases only UI selection and attach state. It never stops
// the worker, its source conversation, or the person's independent Shell.
func (a *App) syncChatSelection() {
	if r, ok := a.selected(); !ok || !a.runMatchesActiveChat(r) {
		a.selectedRun = ""
		a.selectedIdx, a.selectedShownIdx = -1, -1
	}
	if r, ok := a.runByID(a.pendingSelect); !ok || !a.runMatchesActiveChat(r) {
		a.pendingSelect = ""
		a.restoringSelection = false
	}
	a.syncTerminalPanel()
}
