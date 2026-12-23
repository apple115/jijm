package ui

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	ChatContentWidth float32 = 660
	// BandHeight is the window's one top row: the sidebar's first cell with
	// the traffic lights and the wordmark, the chat header, and the tool
	// pane's header all share it. It is 42 DIP — the design's header height,
	// and the band the traffic lights are centered in (see main.go).
	BandHeight float32 = 42
	// The calm reading rhythm: a little more air than the dense variant,
	// enough that a long conversation keeps its structure at a glance.
	ChatHeaderHeight           = BandHeight
	ChatMessageGap     float32 = 10
	ChatMessagePadding float32 = 20
	// Machine events hang behind a light guide, inset from the message
	// column so they read as subordinate log output.
	ChatGuideWidth float32 = 2
	ChatGuideInset float32 = 12
	// ComposerBottomInset is the air under the composer block: the input and
	// its capability line are the last thing in the chat column, so they
	// keep this much room from the window's bottom edge.
	ComposerBottomInset float32 = 12
	// InspectorHeaderHeight is the one header row every inspector page
	// shares, aligned with the chat header at the window's top edge.
	InspectorHeaderHeight float32 = 42
	// ChatNavigationWidth is the turn ruler's column at the thread's right
	// edge.
	ChatNavigationWidth float32 = 33
	// ChatNavigationInset is that column's distance from the pane's edges.
	ChatNavigationInset float32 = 10
	// ChatNavigationMinHeight is the ruler's shortest height that still
	// leaves the composer its room.
	ChatNavigationMinHeight float32 = 260
	// ChatSearchBarHeight is the search bar's one row; the ruler inside the
	// list subtracts it so it still starts under the rail when the bar is up.
	ChatSearchBarHeight float32 = 40
	// RowHeightList is one line of a list a person scans: a title, its data
	// and air above and below, matching the sidebar's own rows.
	RowHeightList float32 = 32
	// RowHeightDense is the same row in a picker read as a table — a file
	// tree, a command catalogue — where more lines matter more than air.
	RowHeightDense float32 = 28
)

// ListRowExitTransition collapses and fades removed list rows while keeping
// remaining siblings sliding smoothly in step with the collapsing row.
var ListRowExitTransition = s.Of(
	s.Exit(s.Opacity(0), s.Height(0)),
	ui.Animate(&ui.Transition{
		Animation:    ui.Animation{Duration: scaled(Motion().ListDuration, Motion().Speed), Ease: FastOut()},
		ExitDuration: scaled(150, Motion().Speed),
		ExitEase:     FastOut(),
		Height:       true,
		Opacity:      true,
		Position:     true,
	}),
)

// ChipExitTransition collapses and fades removed attachment chips smoothly.
var ChipExitTransition = s.Of(
	s.Exit(s.Opacity(0), s.Height(0), s.Scale(0.9)),
	ui.Animate(&ui.Transition{
		Animation:    ui.Animation{Duration: scaled(160, Motion().Speed), Ease: FastOut()},
		ExitDuration: scaled(140, Motion().Speed),
		ExitEase:     FastOut(),
		Height:       true,
		Opacity:      true,
		Pose:         true,
		Position:     true,
	}),
)

var (
	LightAppearance = AppAppearance(ui.LightTheme())
	DarkAppearance  = AppAppearance(ui.DarkTheme())
)

// The design's palette: one sheet of paper in three depths, one hairline,
// and one ink. Colour is reserved for meaning — crimson only for something
// that runs or something that cannot be undone, jade only for what landed.
const (
	PaperCanvas     = "#FFFFFF"
	PaperInspector  = "#FCFCFB"
	PaperSidebar    = "#FCFCFB"
	SidebarPaper    = "#FAFAF8"
	SandSubtle      = "#F4F4F1"
	SandSelected    = "#ECECE7"
	SandRowSelected = "#E2DFD7"
	InkPrimary      = "#1B1B18"
	InkSecondary    = "#67665F"
	InkTertiary     = "#95948C"
	HairlineSand    = "#E8E7E3"
	CrimsonMuji     = "#C4342F"
	JadeApple       = "#217A50"
	AmberWarn       = "#96620B"
)

// SidebarSelectedFill is the selected list row: the artboard's soft sand in
// the light appearance, and the theme's pressed surface in the dark one.
func SidebarSelectedFill(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfacePressed
	}
	return s.Hex(SandRowSelected)
}

// InkTertiaryColor is the muted ink one step lighter than TextMuted: ages,
// counts and shortcut glyphs sit on it and never compete with a sentence.
func InkTertiaryColor(t *ui.Theme) s.Color {
	return t.TextMuted.Mix(t.Background, 0.30)
}

func UnreadDotColor(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#70B8FF")
	}
	return s.Hex("#2D5B8E")
}

// HibernatedInkColor is the title ink of a chat whose engine the host
// reclaimed: one step lighter than Text, so a sleeping row reads quieter
// without looking disabled.
func HibernatedInkColor(t *ui.Theme) s.Color { return t.Text.Alpha(0.66) }

// HibernatedMutedColor is the preview ink of that same row.
func HibernatedMutedColor(t *ui.Theme) s.Color { return t.TextMuted.Alpha(0.72) }

// Keep the system font and native spacing, with a 13px control baseline.
func AppAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.FontSize = 13
	if t.Dark {
		// The dark appearance keeps the roles rather than inverting them:
		// paper becomes graphite, the hairline stays one step above it, and
		// the ink action becomes the paper one.
		t.Background = s.Hex("#111110") // Radix Sand 1
		t.Surface = s.Hex("#191918")    // Radix Sand 2
		t.SurfaceHover = s.Hex("#222221")
		t.SurfacePressed = s.Hex("#2A2A28")
		t.Border = s.Hex("#31312E")
		t.Text = s.Hex("#EEEEEC") // Radix Sand 12
		t.TextMuted = s.Hex("#B5B3AD")
		t.Accent = s.Hex("#EEEEEC")
		t.AccentHover = s.Hex("#B5B3AD")
		t.AccentPressed = s.Hex("#7C7B74")
		t.AccentText = s.Hex("#111110")
		t.Danger = s.Hex("#FF9592")  // Radix Red 11
		t.Warning = s.Hex("#FFCA16") // Radix Amber 11
		t.Success = s.Hex("#3DD68C") // Radix Green 11
		t.Selection = s.RGBA(238, 238, 236, 0.20)
		t.Focus = s.RGBA(238, 238, 236, 0.28)
	} else {
		t.Background = s.Hex(PaperCanvas)
		t.Surface = s.Hex(PaperSidebar)
		t.SurfaceHover = s.Hex(SandSubtle)
		t.SurfacePressed = s.Hex(SandSelected)
		t.Border = s.Hex(HairlineSand)
		t.Text = s.Hex(InkPrimary)
		t.TextMuted = s.Hex(InkSecondary)
		// The one action is ink, not a hue: the accent exists for focus and
		// for the selected tab's rule, and it is the same ink.
		t.Accent = s.Hex(InkPrimary)
		t.AccentHover = s.Hex(InkSecondary)
		t.AccentPressed = s.Hex(InkTertiary)
		t.AccentText = s.Hex(PaperCanvas)
		t.Danger = s.Hex(CrimsonMuji)
		t.Warning = s.Hex(AmberWarn)
		t.Success = s.Hex(JadeApple)
		t.Selection = s.RGBA(27, 27, 24, 0.16)
		t.Focus = s.RGBA(27, 27, 24, 0.20)
	}
	// Overlay scroll bars: thin and faint at rest; near an edge the thumb
	// widens and its track shows, and dragging darkens it.
	t.ScrollbarWidth = 4
	t.ScrollbarStyle = ui.ScrollbarStyle{
		HoverWidth: 8,
		HoverZone:  14,
		Track:      t.Border,
		Thumb:      t.Border.Mix(t.TextMuted, 0.18),
		Hover:      t.Border.Mix(t.TextMuted, 0.45),
		Active:     t.Border.Mix(t.TextMuted, 0.72),
	}
	return &t
}

// InspectorSurface is the paper the right column is printed on: one step
// darker than the conversation, so a card (a memory entry, a commit patch, a
// command row) reads as a card without a border of its own.
func InspectorSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(PaperInspector)
}

// RaisedSurface is the surface that sits above the page: white in the light
// appearance, and the theme's own surface in dark where it already reads
// raised against the background. A card on the inspector's paper uses it;
// so does the composer and the tool rail.
func RaisedSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(PaperCanvas)
}

// GroupSurface is the borderless pale fill for grouped facts, settings blocks,
// and list cards: clearly distinct from Background in both light and dark modes
// so borders can be reserved for standalone objects.
func GroupSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(SandSubtle)
}

// ControlSurface is the borderless fill for segmented tracks, key caps, and
// neutral chips resting on Surface or GroupSurface.
func ControlSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfaceHover
	}
	return s.Hex(SandSelected)
}

// ChatGuideColor is the light neutral rule behind tool rows and worker
// events: a border faded toward the page so it guides without competing.
func ChatGuideColor(t *ui.Theme) s.Color {
	return t.Border.Mix(t.Background, 0.5)
}

// ChatErrorGuideColor is the left rule of an error notice: Danger toned
// slightly toward the page so it anchors the row without shouting.
func ChatErrorGuideColor(t *ui.Theme) s.Color {
	return t.Danger.Mix(t.Background, 0.2)
}

// ChatFailureSurface is the one tinted container in the transcript: a soft
// red card for a failed call. Everything else stays on the page.
func ChatFailureSurface(t *ui.Theme) s.Color {
	return t.Danger.Mix(t.Background, 0.93)
}

// Reserve a full layout pixel so a half-pixel stroke survives 1x snapping.
func Hairline(color s.Color, vertical bool) ui.Element {
	line := ui.Box().Style(s.NoShrink(true))
	if vertical {
		line.Style(s.Width(1), s.Height(s.Fill))
	} else {
		line.Style(s.Height(1), s.Width(s.Fill))
	}
	return line.Draw(func(p *ui.Painter, r ui.Rect) {
		var path ui.Path
		if vertical {
			path.MoveTo(r.X+r.W/2, r.Y).LineTo(r.X+r.W/2, r.Y+r.H)
		} else {
			path.MoveTo(r.X, r.Y+r.H/2).LineTo(r.X+r.W, r.Y+r.H/2)
		}
		p.StrokePath(&path, 0.5, color)
	})
}

// Lists use Accent as a solid selection fill. In auxiliary panes the
// selection stays neutral, with status and error glyphs retaining meaning.
func SidebarAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.Background = base.Surface
	if !base.Dark {
		// The artboard's paper belongs to the sidebar alone; the rest of the
		// app keeps the shared surface it had.
		t.Background = s.Hex(SidebarPaper)
		t.Surface = s.Hex(SidebarPaper)
	}
	// A selected sidebar row is the artboard's soft sand, never a hue.
	t.Accent, t.AccentText = SidebarSelectedFill(base), base.Text
	return &t
}

// ActionInk is the glyph ink of a settings row action. TextMuted alone is
// too faint for a lone 13px stroke on the dialog surface, so idle icons sit
// closer to body text and hover reaches it outright.
func ActionInk(t *ui.Theme, hovered bool) s.Color {
	if hovered {
		return t.Text
	}
	return t.TextMuted.Mix(t.Text, 0.55)
}

// SettingsTextPrimary is the settings pages' body ink.
func SettingsTextPrimary(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Text
	}
	return s.Hex("#181818")
}

// SettingsTextSecondary is the settings pages' muted ink.
func SettingsTextSecondary(t *ui.Theme) s.Color {
	if t.Dark {
		return t.TextMuted
	}
	return s.Hex("#6A6A6A")
}

// SettingsAccent is the settings pages' link ink.
func SettingsAccent(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#2997FF")
	}
	return s.Hex("#0071E3")
}

// SettingsSurface is the settings pages' raised surface.
func SettingsSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex("#F5F5F7")
}

// SettingsSurfaceHover is the settings pages' hovered surface.
func SettingsSurfaceHover(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfaceHover
	}
	return s.Hex("#EBEBF0")
}

// MarginAttr is s.Margin for the slice the app's margin helpers return.
func MarginAttr(vals []float32) s.Attr {
	if len(vals) == 0 {
		return s.Margin(0)
	}
	return s.Margin(vals[0], vals[1:]...)
}

var PopoverIn = PopoverMotion()

func ItemStagger(i int) s.Attr {
	return MenuItemMotion(i)
}

func ItemColorMotion() s.Attr {
	return s.Of(ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 100 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
	}))
}

// MenuScrollbar caps the thumb of menus, palettes and other short scrolling
// lists at two fifths of their track, so a list overflowing by a row or two
// still reads as scrollable rather than drawing a nearly full thumb.
var MenuScrollbar = ui.ScrollbarStyle{MaxLengthRatio: 0.4}
