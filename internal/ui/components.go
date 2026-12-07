package ui

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func IconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	b := ui.ButtonBase().Style(
		s.Padding(5),
		s.Radius(6),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfaceHover), s.Scale(0.94)),
		s.Disabled(s.Opacity(0.35)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 110 * time.Millisecond, Ease: ui.EaseOut},
			Colors:    true,
			Pose:      true,
		}),
	).Label(label).Tooltip(tip).Disabled(disabled).Children(func() {
		ui.Icon(ic).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(fn)
	return b
}

// DialogScrim is the one dimming layer: the paper itself, one step darker,
// rather than a grey veil over it. 12% ink keeps the conversation readable
// behind the modal, which is the point of a native sheet.
func DialogScrim(t *ui.Theme) s.Color {
	if t.Dark {
		return s.RGBA(0, 0, 0, 0.45)
	}
	return s.RGBA(31, 30, 28, 0.12)
}

func DialogRule() {
	Hairline(s.Palette.Border, false)
}

// ManagementDialog shares the larger dialog's surface and native focus
// handling, but fits its contents instead of reserving a two-pane workspace.
func ManagementDialog(open *ui.Signal[bool], label string, body func(width, height float32, panel ui.Element)) {
	c := ui.Current()
	t := c.Theme()
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(DialogScrim(t)))
		size := c.Size()
		ui.Dynamic(func() {
			sz := size.Get()
			width, height := min(float32(560), sz.Width-32), sz.Height-32
			panel.Style(
				s.Width(width),
				s.MaxHeight(height),
				s.Padding(20),
				s.Gap(12),
				s.Radius(12),
				s.Background(RaisedSurface(t)),
				s.BorderWidth(0.5),
				s.BorderColor(s.Palette.Border),
			).Label(label)
			body(width-40, height-40, panel)
		})
	})
}
