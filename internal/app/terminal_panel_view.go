package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const (
	// The secondary stream keeps a fixed slice of the wide inspector, below
	// a thin divider and its own quiet header.
	terminalSecondaryHeight     float32 = 160
	terminalSecondaryHeadHeight float32 = 30
	terminalDividerHeight       float32 = 6
)

// An open shackle reads as "typing is live"; the closed lock of
// iconLock marks a read-only observe stream.
var iconTerminalUnlock = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none"><path d="M7.75 10.75V7A4.25 4.25 0 0 1 16.25 7V8.3" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M4.75 16C4.75 14.185 4.75 12.654 5.702 11.702C6.654 10.75 8.185 10.75 10 10.75L14 10.75C15.815 10.75 17.346 10.75 18.298 11.702C19.25 12.654 19.25 14.185 19.25 16L19.25 16C19.25 17.815 19.25 19.346 18.298 20.298C17.346 21.25 15.815 21.25 14 21.25L10 21.25C8.185 21.25 6.654 21.25 5.702 20.298C4.75 19.346 4.75 17.815 4.75 16Z" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/><path d="M12 14.3L12 17.625" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/></svg>`)

func terminalExitIcon(t *ui.Theme, err error) (*ui.SVG, s.Color, string) {
	clean, tip := terminalExitSummary(err)
	if clean {
		return jui.IconCheck, t.Success, tip
	}
	return jui.IconAlert, t.Danger, tip
}
