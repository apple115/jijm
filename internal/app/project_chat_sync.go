package app

// syncOrchestratorProject keeps every chat's project binding honest against
// the workspace document and replays the history a project list change made
// readable.
func (a *App) syncOrchestratorProject() {
	// Before jijm.projects arrives every lookup fails; a project id is
	// not stale until a list has actually been read. applyProjects installs
	// the list before it calls here, so a non-empty list is authoritative.
	if !a.projectsLoaded && len(a.projects) == 0 {
		for _, ch := range a.chats {
			a.replayChatHistory(ch)
		}
		return
	}

	// A deleted project must not stay bound to any chat, not only the one
	// on screen. A project this replica's list merely lacks is not deleted:
	// the list can be stale, and clearing here wrote the empty binding back
	// to every replica (the host that ungrouped Work's chats had not
	// refreshed its list since it started). Only the workspace tombstone may
	// unbind; an unknown id asks for a document read instead.
	changed := false
	stale := false
	for _, ch := range a.chats {
		if ch.meta.ProjectID == "" {
			continue
		}
		if _, ok := a.projectByID(ch.meta.ProjectID); ok {
			continue
		}
		if a.projectTombstoned(ch.meta.ProjectID) {
			ch.meta.ProjectID = ""
			changed = true
			continue
		}
		stale = true
	}
	if a.selectedProjectID != "" {
		if _, ok := a.projectByID(a.selectedProjectID); !ok {
			if a.projectTombstoned(a.selectedProjectID) {
				a.selectedProjectID = ""
				queueSettings(func(s *settingsState) { s.SelectedProject = "" })
				changed = true
			} else {
				stale = true
			}
		}
	}
	if stale {
		// Read the document again. A version change installs the list and
		// this pass runs again with the row that was missing.
		a.refreshProjects()
	}
	if changed {
		a.persistActiveProject()
		a.saveChats()
	}
	// The project list just arrived or changed: a chat whose rows were
	// waiting on it replays its history now.
	for _, ch := range a.chats {
		a.replayChatHistory(ch)
	}
}

// projectTombstoned reports whether the workspace document itself marks one
// project deleted. A project missing from the loaded list is not enough: that
// list can be stale, and only the document's tombstone may unbind a chat.
func (a *App) projectTombstoned(projectID string) bool {
	return a.localDocs != nil && a.localDocs.ProjectDeleted(projectID)
}
