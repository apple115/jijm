package app

import (
	"github.com/egoist/mygo/ui"
)

func statusIcon(r Run) *ui.SVG {
	return sidebarRunStatusIcon(r).rest
}
