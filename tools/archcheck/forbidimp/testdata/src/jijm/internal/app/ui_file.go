package app

import (
	"github.com/egoist/mygo/ui"

	_ "jijm/internal/platform" // want `forbidimp: UI file importing mygo/ui must not import L2 infrastructure`
)

var _ = ui.Text("x")
