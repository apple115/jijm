package app

import (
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
var iconTerminalUnlock = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 9.9-1"/></svg>`)

func terminalExitIcon(t *ui.Theme, err error) (*ui.SVG, ui.Color, string) {
	clean, tip := terminalExitSummary(err)
	if clean {
		return jui.IconCheck, t.Success, tip
	}
	return jui.IconAlert, t.Danger, tip
}
