package app

func (a *App) syncOrchestratorProject() {

	if !a.projectsLoaded && len(a.projects) == 0 {
		if active := a.active(); active != nil {
			a.replayChatHistory(active)
		}
		return
	}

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

		a.refreshProjects()
	}
	if changed {
		a.persistActiveProject()
		a.saveChats()
	}

	if active := a.active(); active != nil {
		a.replayChatHistory(active)
	}
}

func (a *App) projectTombstoned(projectID string) bool {
	return a.localDocs != nil && a.localDocs.ProjectDeleted(projectID)
}
