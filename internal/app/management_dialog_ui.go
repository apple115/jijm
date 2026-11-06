package app

import "github.com/egoist/mygo/ui"

// These compact dialogs share the larger dialog's surface and native focus
// handling, but fit their contents instead of reserving a two-pane workspace.
func managementDialog(c *ui.Context, open *bool, label string, body func(width, height float32, panel ui.Element)) {
	ui.DialogBase(c, open, func(back, panel ui.Element) {
		w, h := c.Size()
		width, height := min(float32(560), w-32), h-32
		back.Background(ui.RGBA(0, 0, 0, 0.4))
		panel.Width(width).MaxHeight(height).Padding(20).Gap(12).
			Radius(12).Background(c.Theme().Background).Border(0.5, c.Theme().Border).Label(label)
		body(width-40, height-40, panel)
	})
}
