package ui

import (
	"time"

	"github.com/egoist/mygo/ui"
)

func IconButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
	})
	if disabled {
		b.Opacity(0.35)
	} else {
		press := b.Animate(ButtonPressKey{}, PressTarget(b), 110*time.Millisecond)
		b.Scale(1-0.06*press, 1-0.06*press)
		if b.Pressed() || b.Hovered() {
			b.Background(t.SurfaceHover)
		}
	}
	if b.Clicked() {
		fn()
	}
	return b
}

type ButtonPressKey struct{}

func PressTarget(b ui.Element) float32 {
	if b.Pressed() {
		return 1
	}
	return 0
}

// DialogScrim is the one dimming layer: the paper itself, one step darker,
// rather than a grey veil over it. 12% ink keeps the conversation readable
// behind the modal, which is the point of a native sheet.
func DialogScrim(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.RGBA(0, 0, 0, 0.45)
	}
	return ui.RGBA(31, 30, 28, 0.12)
}

func DialogRule(c *ui.Context) {
	Hairline(c, c.Theme().Border, false)
}

// ManagementDialog shares the larger dialog's surface and native focus
// handling, but fits its contents instead of reserving a two-pane workspace.
func ManagementDialog(c *ui.Context, open *bool, label string, body func(width, height float32, panel ui.Element)) {
	t := c.Theme()
	ui.DialogBase(c, open, func(back, panel ui.Element) {
		w, h := c.Size()
		width, height := min(float32(560), w-32), h-32
		back.Background(DialogScrim(t))
		panel.Width(width).MaxHeight(height).Padding(20).Gap(12).
			Radius(12).Background(RaisedSurface(t)).Border(0.5, t.Border).Label(label)
		body(width-40, height-40, panel)
	})
}
