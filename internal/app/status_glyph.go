package app

import (
	"github.com/egoist/mygo/ui"
)

// statusIcon returns the glyph for a run's state, without drawing it. The
// state word stays in the tooltip; a blocked run is the same roadblock
// whichever kind of answer it waits for.
func statusIcon(r Run) *ui.SVG {
	return sidebarRunStatusIcon(r).rest
}
