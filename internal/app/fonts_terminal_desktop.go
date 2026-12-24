//go:build !ios

package app

import "github.com/egoist/mygo/plugins/terminal"

func (a *App) applyTerminalFont(screen terminalScreen, applied *terminalFontState) {
	if screen == nil {
		return
	}

	font := terminal.Font{Family: a.fontFamily(fontTerminal), Size: textSize(textTerminal, 0), LineHeight: 0.94, CellWidth: 0.95}
	if *applied == (terminalFontState{family: font.Family, size: font.Size}) {
		return
	}
	if screen, ok := screen.(interface{ SetFont(terminal.Font) }); ok {
		screen.SetFont(font)
		*applied = terminalFontState{family: font.Family, size: font.Size}
	}
}
