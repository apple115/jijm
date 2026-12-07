package ui

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type iconHover struct {
	frame *ui.SVG
	spin  float32
}

func iconHoverOf(ic *ui.SVG) iconHover {
	switch ic {
	case IconTrash:
		return iconHover{frame: IconTrashHover}
	case IconSave:
		return iconHover{frame: IconSaveHover}
	case IconStop:
		return iconHover{frame: IconStopHover}
	case IconRefresh:
		return iconHover{spin: 360}
	}
	return iconHover{}
}

func SpinIcon(ic *ui.SVG, size, deg float32, hovered *ui.Signal[bool]) ui.Element {
	return ui.Icon(ic).Style(
		s.FontSize(size),
		s.TextColor(s.Palette.TextMuted),
		s.NoShrink(true),
		s.Rotate(func() float32 {
			if hovered.Get() {
				return deg
			}
			return 0
		}),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 420 * time.Millisecond, Ease: ui.EaseOut},
			Pose:      true,
		}),
	)
}

func HoverIcon(ic *ui.SVG, size float32, hovered *ui.Signal[bool]) ui.Element {
	h := iconHoverOf(ic)
	if h.spin != 0 {
		return SpinIcon(ic, size, h.spin, hovered)
	}
	if h.frame == nil {
		return ui.Icon(ic).Style(s.FontSize(size), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	}
	layer := func(svg *ui.SVG, shown bool) {
		ui.Icon(svg).Style(
			s.Position(s.Absolute),
			s.Left(0),
			s.Top(0),
			s.FontSize(size),
			s.TextColor(s.Palette.TextMuted),
			s.Opacity(func() float32 {
				if hovered.Get() == shown {
					return 1
				}
				return 0
			}),
			ui.Animate(&ui.Transition{
				Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut},
				Opacity:   true,
			}),
		)
	}
	return ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Position(s.Relative)).Children(func() {
		layer(ic, false)
		layer(h.frame, true)
	})
}

func IconButton(ic *ui.SVG, label, tip string, disabled bool, fn func()) ui.Element {
	hovered := ui.NewSignal(false)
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
	).Label(label).Tooltip(tip).Disabled(disabled)
	b.OnHover(func(in bool) { hovered.Set(in) })
	b.Children(func() {
		HoverIcon(ic, 13, hovered)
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
	return s.RGBA(27, 27, 24, 0.12)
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
				DialogPanelIn,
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

var DialogPanelIn = s.Of(
	s.Enter(s.Opacity(0), s.Scale(0.96)),
	s.Exit(s.Opacity(0), s.Scale(0.96)),
	ui.Animate(&ui.Transition{
		Animation:    ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
		Opacity:      true,
		Pose:         true,
		ExitDuration: 140 * time.Millisecond,
	}),
)
