//go:build ios

package app

func (a *App) applyTerminalFont(screen terminalScreen, applied *terminalFontState) {
	if screen == nil {
		return
	}
	next := terminalFontState{family: a.fontFamily(fontTerminal), size: textSize(textTerminal, 0)}
	if *applied == next {
		return
	}
	if ts, ok := screen.(*iosTermScreen); ok && ts != nil {
		ts.mu.Lock()
		ts.fontSize = float64(next.size)
		dark := ts.dark
		ts.mu.Unlock()
		ts.view.SetAppearance(dark, float64(next.size))
	}
	*applied = next
}
