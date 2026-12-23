//go:build !ios

package app

import "github.com/egoist/mygo/plugins/terminal"

// SetFont redraws the existing emulator. Calling it only when the applied
// font actually differs also leaves terminal zoom alone during ordinary
// frames.
func (a *App) applyTerminalFont(screen terminalScreen, applied *terminalFontState) {
	if screen == nil {
		return
	}
	// The emulator rounds cell widths up to whole display pixels. At 1x
	// scale that turns a 7.2px advance (JetBrains Mono at 12pt) into an
	// 8px cell, leaving a blank pixel column between every pair of
	// glyphs. CellWidth 0.95 cancels most of that rounding bias at 1x
	// and stays within a few percent of the advance at 2x.
	font := terminal.Font{Family: a.fontFamily(fontTerminal), Size: textSize(textTerminal, 0), LineHeight: 0.94, CellWidth: 0.95}
	if *applied == (terminalFontState{family: font.Family, size: font.Size}) {
		return
	}
	if screen, ok := screen.(interface{ SetFont(terminal.Font) }); ok {
		screen.SetFont(font)
		*applied = terminalFontState{family: font.Family, size: font.Size}
	}
}
