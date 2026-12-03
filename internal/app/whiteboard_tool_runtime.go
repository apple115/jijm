package app

func (a *App) whiteboardToolRuntime() whiteboardToolRuntime {
	return whiteboardToolRuntime{
		Submit: a.submit,
		Terminal: whiteboardTerminalRuntime{
			Open: func(item *terminalItem) {
				if item != nil && a.terminals.selected == item {
					a.openTerminalStream(item)
				}
			},
			FullView:  a.selectTerminal,
			NewShell:  func() { a.newTerminal(a.terminalDefaultOn()) },
			ApplyFont: a.applyTerminalFont,
		},
	}
}

func (a *App) resolveWhiteboardGitTarget() (whiteboardGitTarget, bool) {
	req, ok := a.gitTarget()
	if !ok {
		return whiteboardGitTarget{}, false
	}
	g, ref, ok := a.gitReadSource(req.runID, req.on, req.cwd, req.repo)
	if !ok {
		return whiteboardGitTarget{}, false
	}
	return newWhiteboardGitTarget(g, ref, req.on, req.cwd, req.repo)
}

func (a *App) resolveWhiteboardFilesTarget(input string) (whiteboardFilesTarget, bool) {
	base, ok := a.filesTarget()
	if !ok {
		return whiteboardFilesTarget{}, false
	}
	source, ok := a.filesSourceFor(base)
	if !ok {
		return whiteboardFilesTarget{}, false
	}
	return whiteboardFilesTargetFromInput(source.files, source.ref, base.On, base.Root, input)
}

func (a *App) resolveWhiteboardTerminalTarget() (whiteboardTerminalTarget, bool) {
	item := a.terminals.selected
	if item == nil {
		item = a.reusableTerminal()
	}
	if item == nil {
		item = a.createTerminal(a.terminalDefaultOn())
	}
	if item == nil {
		return whiteboardTerminalTarget{}, false
	}
	prev := a.terminals.selected
	a.terminals.selected = item
	if prev != nil && prev != item {
		a.detachTerminal(prev)
	}
	a.openTerminalStream(item)
	return newWhiteboardTerminalTarget(item)
}

func (a *App) terminalDefaultOn() string {
	on, _ := a.terminalDefaultTarget()
	return on
}
