package app

import "github.com/egoist/mygo/ui"

// Keep the native dialog's dismissal and focus handling, with room for two panes.
func dialogPanel(c *ui.Context, open *bool, label string, height float32, body func(width, height float32)) {
	ui.DialogBase(c, open, func(back, panel ui.Element) {
		w, h := c.Size()
		width, height := min(float32(740), w-32), min(height, h-32)
		back.Background(ui.RGBA(0, 0, 0, 0.4))
		panel.Width(width).Height(height).Padding(20).Gap(12).
			Radius(12).Background(c.Theme().Background).Label(label).
			BorderWidth(0.5).BorderColor(c.Theme().Border)
		body(width-40, height-40)
	})
}

func dialogRule(c *ui.Context) {
	hairline(c, c.Theme().Border, false)
}

func dialogHeader(c *ui.Context, glyph *ui.SVG, label, machine, closeLabel string, close func()) {
	t := c.Theme()
	ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, glyph).FontSize(17).TextColor(t.TextMuted).Label(label)
		if machine != "" {
			ui.Icon(c, iconServer).FontSize(12).TextColor(t.TextMuted).Tooltip("host")
			ui.Text(c, machine).FontSize(12).TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1).Tooltip(machine)
		} else {
			ui.Spacer(c)
		}
		iconButton(c, iconEsc, closeLabel, "关闭", false, close)
	})
	dialogRule(c)
}
