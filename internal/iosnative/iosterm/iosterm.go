// Package iosterm embeds SwiftTerm as a MyGo iOS native terminal view.
package iosterm

import (
	"io"

	"github.com/egoist/mygo/native"
)

// TermSize describes the terminal character grid.
type TermSize struct {
	Cols int
	Rows int
}

// TermView renders an interactive VT100/xterm terminal on iOS and iPadOS.
//
//mygo:native
type TermView interface {
	native.View
	io.Closer
	// Feed appends raw PTY output bytes into the emulator.
	Feed(data []byte)
	// SetAppearance updates light/dark colors and monospaced font size.
	SetAppearance(dark bool, fontSize float64)
	// Focus shows the software keyboard on this terminal.
	Focus()
	// Blur hides the software keyboard from this terminal.
	Blur()
	// ToggleFocus hides the software keyboard when this terminal holds
	// first responder, and shows it otherwise. Deciding on the native
	// side keeps the toggle correct when the terminal itself was tapped
	// to focus, which Go never sees.
	ToggleFocus()
	// SendActionKey sends a named mobile shortcut key (esc, tab, shiftTab, enter,
	// up, down, left, right, home, end, pageUp, pageDown, ctrlC, ctrlD, ctrlL, ctrlZ).
	SendActionKey(key string)
	// Reset clears the terminal state.
	Reset()
	// GetSize returns the current column and row count.
	GetSize() TermSize
	// PlainText returns visible plain text from the buffer.
	PlainText() string
	// OnInput delivers raw bytes typed or pasted by the user.
	OnInput(f func(data []byte)) io.Closer
	// OnResize notifies Go when the terminal grid changes size.
	OnResize(f func(cols, rows int)) io.Closer
}
