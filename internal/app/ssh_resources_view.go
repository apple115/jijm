package app

import (
	"github.com/egoist/mygo/ui"
)

func sshResourceButton(c *ui.Context, text, label string, action func()) {
	actionButton(c, actionNeutral, text, label, "", false, action)
}
