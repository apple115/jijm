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

// The resolvers capture the active project's concrete host, directory and
// terminal at open. The layout then keeps that identity: a later project or
// chat selection can only make the captured target unavailable, never move
// it.
func (a *App) resolveWhiteboardGitTarget() (whiteboardGitTarget, bool) {
	return a.whiteboardGitTarget()
}

func (a *App) resolveWhiteboardFilesTarget(input string) (whiteboardFilesTarget, bool) {
	return a.resolveWhiteboardFilesInput(input)
}

func (a *App) resolveWhiteboardTerminalTarget() (whiteboardTerminalTarget, bool) {
	return a.whiteboardTerminalTarget()
}

func (a *App) terminalDefaultOn() string {
	on, _ := a.terminalDefaultTarget()
	return on
}
