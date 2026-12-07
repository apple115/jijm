package app

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	chatContentWidth float32 = 680
	// bandHeight is the window's one top row: the sidebar's first cell with
	// the traffic lights and the wordmark, the chat header, and the tool
	// pane's header all share it. It is 42 DIP — the design's header height,
	// and the band the traffic lights are centered in (see main.go).
	bandHeight float32 = 42
	// The workbench's own band is one continuous 38 DIP strip above the rail
	// and the page. Tabs are 26 DIP, centered, so an active tab's bottom sits
	// 6 DIP above the page surface.
	workbenchBandHeight        float32 = 38
	workbenchTabWidth          float32 = 170
	workbenchTabHeight         float32 = 26
	workbenchTabGap            float32 = 2
	workbenchTabStart          float32 = 228
	workbenchTabStartCollapsed float32 = 126
	// workbenchPageInset is the air between the page surface and the
	// window's right, bottom and left edges. The top edge is the band.
	workbenchPageInset float32 = 4
	// The calm reading rhythm: a little more air than the dense variant,
	// enough that a long conversation keeps its structure at a glance.
	chatHeaderHeight           = bandHeight
	chatMessageGap     float32 = 10
	chatMessagePadding float32 = 20
	// Machine events hang behind a light guide, inset from the message
	// column so they read as subordinate log output.
	chatGuideWidth float32 = 2
	chatGuideInset float32 = 12
	// composerBottomInset is the air under the composer block: the input and
	// its capability line are the last thing in the chat column, so they
	// keep this much room from the window's bottom edge.
	composerBottomInset float32 = 24
	// inspectorHeaderHeight is the one header row every inspector page
	// shares, aligned with the chat header at the window's top edge.
	inspectorHeaderHeight float32 = 42
	// chatSearchBarHeight is the search bar's one row above the thread.
	chatSearchBarHeight float32 = 40
	// rowHeightList is one line of a list a person scans: a title, its data
	// and air above and below, matching the sidebar's own rows.
	rowHeightList float32 = 32
	// rowHeightDense is the same row in a picker read as a table — a file
	// tree, a command catalogue — where more lines matter more than air.
	rowHeightDense float32 = 28
)

// listRowExitTransition collapses and fades removed list rows while keeping
// remaining siblings sliding smoothly in step with the collapsing row.
var listRowExitTransition = s.Of(
	s.Exit(s.Opacity(0), s.Height(0)),
	ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut},
		Height:    true,
		Opacity:   true,
		Position:  true,
	}),
)

// chipExitTransition collapses and fades removed attachment chips smoothly.
var chipExitTransition = s.Of(
	s.Exit(s.Opacity(0), s.Height(0), s.Scale(0.9)),
	ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut},
		Height:    true,
		Opacity:   true,
		Pose:      true,
		Position:  true,
	}),
)

var (
	lightAppearance = appAppearance(ui.LightTheme())
	darkAppearance  = appAppearance(ui.DarkTheme())
)

// The design's palette: one sheet of paper in three depths, one hairline,
// and one ink. Colour is reserved for meaning — crimson only for something
// that runs or something that cannot be undone, jade only for what landed.
const (
	paperCanvas     = "#FFFFFF"
	paperInspector  = "#FCFCFB"
	paperSidebar    = "#FCFCFB"
	sidebarPaper    = "#FAFAF8"
	sandSubtle      = "#F4F4F1"
	sandSelected    = "#ECECE7"
	sandRowSelected = "#ECECE7"
	inkPrimary      = "#1B1B18"
	inkSecondary    = "#67665F"
	inkTertiary     = "#95948C"
	hairlineSand    = "#E8E7E3"
	crimsonMuji     = "#C4342F"
	jadeApple       = "#217A50"
	amberWarn       = "#96620B"
)

// sidebarSelectedFill is the selected list row: the artboard's soft sand in
// the light appearance, and the theme's pressed surface in the dark one.
func sidebarSelectedFill(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfacePressed
	}
	return s.Hex(sandRowSelected)
}

// inkTertiaryColor is the muted ink one step lighter than TextMuted: ages,
// counts and shortcut glyphs sit on it and never compete with a sentence.
func inkTertiaryColor(t *ui.Theme) s.Color {
	return t.TextMuted.Mix(t.Background, 0.30)
}

func unreadDotColor(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#70B8FF")
	}
	return s.Hex("#2D5B8E")
}

// Keep the system font and native spacing, with a 13px control baseline.
func appAppearance(base *ui.Theme) *ui.Theme {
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
		t.Background = s.Hex(paperCanvas)
		t.Surface = s.Hex(paperSidebar)
		t.SurfaceHover = s.Hex(sandSubtle)
		t.SurfacePressed = s.Hex(sandSelected)
		t.Border = s.Hex(hairlineSand)
		t.Text = s.Hex(inkPrimary)
		t.TextMuted = s.Hex(inkSecondary)
		// The one action is ink, not a hue: the accent exists for focus and
		// for the selected tab's rule, and it is the same ink.
		t.Accent = s.Hex(inkPrimary)
		t.AccentHover = s.Hex(inkSecondary)
		t.AccentPressed = s.Hex(inkTertiary)
		t.AccentText = s.Hex(paperCanvas)
		t.Danger = s.Hex(crimsonMuji)
		t.Warning = s.Hex(amberWarn)
		t.Success = s.Hex(jadeApple)
		t.Selection = s.RGBA(27, 27, 24, 0.16)
		t.Focus = s.RGBA(27, 27, 24, 0.20)
	}
	return &t
}

// inspectorSurface is the paper the right column is printed on: one step
// darker than the conversation, so a card (a memory entry, a commit patch, a
// command row) reads as a card without a border of its own.
func inspectorSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(paperInspector)
}

// raisedSurface is the surface that sits above the page: white in the light
// appearance, and the theme's own surface in dark where it already reads
// raised against the background. A card on the inspector's paper uses it;
// so does the composer and the tool rail.
func raisedSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Surface
	}
	return s.Hex(paperCanvas)
}

// chatGuideColor is the light neutral rule behind tool rows and worker
// events: a border faded toward the page so it guides without competing.
func chatGuideColor(t *ui.Theme) s.Color {
	return t.Border.Mix(t.Background, 0.5)
}

// chatFailureSurface is the one tinted container in the transcript: a soft
// red card for a failed call. Everything else stays on the page.
func chatFailureSurface(t *ui.Theme) s.Color {
	return t.Danger.Mix(t.Background, 0.93)
}

// Reserve a full layout pixel so a half-pixel stroke survives 1x snapping.
func hairline(color s.Color, vertical bool) ui.Element {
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
func sidebarAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.Background = base.Surface
	if !base.Dark {
		// The artboard's paper belongs to the sidebar alone; the rest of the
		// app keeps the shared surface it had.
		t.Background = s.Hex(sidebarPaper)
		t.Surface = s.Hex(sidebarPaper)
	}
	// A selected sidebar row is the artboard's soft sand, never a hue.
	t.Accent, t.AccentText = sidebarSelectedFill(base), base.Text
	return &t
}

// marginAttr is s.Margin for the four-value slice the app's margin helpers
// return.
func marginAttr(vals []float32) s.Attr {
	if len(vals) == 0 {
		return s.Margin(0)
	}
	return s.Margin(vals[0], vals[1:]...)
}

var popoverIn = s.Of(
	s.Enter(s.Opacity(0), s.Scale(0.96)),
	s.Exit(s.Opacity(0), s.Scale(0.96)),
	ui.Animate(&ui.Transition{
		Animation:    ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut},
		Opacity:      true,
		Pose:         true,
		ExitDuration: 100 * time.Millisecond,
	}),
)

func itemStagger(i int) s.Attr {
	if i > 8 {
		i = 8
	}
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(4)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 120 * time.Millisecond, Delay: time.Duration(i) * 20 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
			Pose:      true,
		}),
	)
}

func itemColorMotion() s.Attr {
	return s.Of(ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 100 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
	}))
}
