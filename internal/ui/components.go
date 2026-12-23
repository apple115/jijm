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
		s.MinWidth(HitTargetDesktop),
		s.MinHeight(HitTargetDesktop),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Padding(Space4),
		s.Radius(RadiusSM),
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
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(func() s.Color { return DialogScrim(c.Theme()) }))
		size := c.Size()
		ui.Dynamic(func() {
			t := c.Theme()
			sz := size.Get()
			width, height := min(float32(560), sz.Width-32), sz.Height-32
			panel.Style(
				DialogPanelIn,
				s.Width(width),
				s.MaxHeight(height),
				s.Padding(Space20),
				s.Gap(Space12),
				s.Radius(RadiusMD),
				s.Background(RaisedSurface(t)),
				s.BorderWidth(0.5),
				s.BorderColor(s.Palette.Border),
			).Label(label)
			body(width-40, height-40, panel)
		})
	})
}

var DialogPanelIn = DialogMotion()

// ButtonKind is the shared button vocabulary (shadcn-style variants on
// the mygo base). Secondary is the form's resting face, Primary the one
// ink action, Danger the destructive confirm, Ghost borderless chrome.
type ButtonKind int

const (
	ButtonSecondary ButtonKind = iota
	ButtonPrimary
	ButtonDanger
	ButtonGhost
)

// Button is a labelled form button at the large control height. Colour
// roles come from the theme, so both appearances follow automatically.
func Button(kind ButtonKind, text, label, tip string, disabled bool, fn func()) ui.Element {
	t := ui.Current().Theme()
	attrs := []s.Attr{
		s.Height(ControlHeightLarge),
		s.Padding(0, Space16),
		s.Radius(RadiusSM),
		s.Align(s.Center),
	}
	textColor := t.Text
	switch kind {
	case ButtonPrimary:
		textColor = t.AccentText
		attrs = append(attrs, s.Background(t.Accent))
		if disabled {
			attrs = append(attrs, ui.LiveOpacity(0.4))
		}
	case ButtonDanger:
		textColor = s.Hex("#FFFFFF")
		attrs = append(attrs, s.Background(s.Palette.Danger))
		if disabled {
			attrs = append(attrs, ui.LiveOpacity(0.4))
		} else {
			attrs = append(attrs, s.Hover(s.Background(t.Danger.Mix(t.Text, 0.15))))
		}
	case ButtonGhost:
		attrs = append(attrs, s.Hover(s.Background(s.Palette.SurfaceHover)))
	default: // ButtonSecondary
		attrs = append(attrs,
			s.Background(GroupSurface(t)),
			s.Hover(s.Background(ControlSurface(t))),
		)
	}
	b := ui.ButtonBase().Style(attrs...).Label(label).Disabled(disabled)
	if tip != "" {
		b.Tooltip(tip)
	}
	b.Children(func() {
		ui.Text(text).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(textColor), s.SingleLine(true))
	})
	b.OnClick(func() {
		if !disabled {
			fn()
		}
	})
	return b
}

// FormFieldStyle is the one form-control face shared by text fields,
// selects and comboboxes: borderless, raised one step, large height.
func FormFieldStyle(textColor s.Color) []s.Attr {
	t := ui.Current().Theme()
	return []s.Attr{
		s.FontSize(14),
		s.TextColor(textColor),
		s.BorderWidth(0),
		s.Background(GroupSurface(t)),
		s.Radius(RadiusSM),
		s.Padding(0, Space12),
		s.MinWidth(0),
		s.Grow(1),
		s.Height(ControlHeightLarge),
	}
}

// TextField is a form text input on FormFieldStyle. Mono switches the
// typeface only; text colour stays the theme ink.
func TextField(value *ui.Signal[string], placeholder string, mono bool) *ui.TextInputElement {
	field := ui.TextInputBase(value).Placeholder(placeholder)
	attrs := FormFieldStyle(ui.Current().Theme().Text)
	if mono {
		attrs = append(attrs, s.Font("monospace"))
	}
	field.Style(attrs...)
	return field
}

// ListRowStyle is the shared face of a scanned-list row (sidebar bots,
// rail entries): dense height, small radius, icon-title gap. Selected
// and hover fills are the caller's, via sidebarActiveRow-style overlays.
func ListRowStyle(height float32) s.Attr {
	return s.Of(
		s.Height(height),
		s.NoShrink(true),
		s.Radius(RadiusSM),
		s.Padding(0, Space8),
		s.Gap(Space8),
		s.Align(s.Center),
		s.Justify(s.Start),
	)
}

// SearchFieldOptions configures SearchField. Background is resolved by
// the caller from its theme (palette and archive search sit on
// different faces); everything else is structural.
type SearchFieldOptions struct {
	Placeholder string
	Label       string
	Height      float32
	IconSize    float32
	FontSize    float32
	PaddingH    float32
	Background  s.Color
	AutoFocus   bool
	Trailing    func()
	OnChange    func()
	OnTextKey   func(in *ui.TextInputElement, k ui.TextKey) bool
}

// SearchField is the bordered search row: leading search glyph, a
// borderless input, and an optional trailing slot (hint keycap, clear
// action). The focus ring travels to the row's border.
func SearchField(value *ui.Signal[string], o SearchFieldOptions) ui.Element {
	if o.Height == 0 {
		o.Height = ControlHeightLarge
	}
	if o.IconSize == 0 {
		o.IconSize = 14
	}
	if o.FontSize == 0 {
		o.FontSize = 13
	}
	if o.PaddingH == 0 {
		o.PaddingH = Space8
	}
	row := ui.Row().Style(
		s.Width(s.Fill), s.Height(o.Height), s.Padding(0, o.PaddingH), s.Gap(Space8), s.Align(s.Center),
		s.Radius(RadiusSM), s.Background(o.Background),
		s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
		s.FocusWithin(s.BorderColor(s.Palette.Focus)),
	)
	if o.Label != "" {
		row.Label(o.Label + " row")
	}
	row.Children(func() {
		ui.Icon(IconSearch).Style(s.FontSize(o.IconSize), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		in := ui.TextInputBase(value)
		in.Placeholder(o.Placeholder).Label(o.Label).
			Style(s.Grow(1), s.BorderWidth(0), s.Background(s.Transparent), s.Padding(SpaceTight, 0), s.FontSize(o.FontSize))
		if o.AutoFocus {
			in.AutoFocus()
		}
		if o.OnChange != nil {
			in.OnChange(o.OnChange)
		}
		if o.OnTextKey != nil {
			cb := o.OnTextKey
			in.OnTextKey(func(k ui.TextKey) bool { return cb(in, k) })
		}
		if o.Trailing != nil {
			o.Trailing()
		}
	})
	return row
}
