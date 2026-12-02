package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	chatContentWidth float32 = 680
	// bandHeight is the window's one top row: the sidebar's first cell with
	// the traffic lights and the wordmark, the chat header, and the tool
	// pane's header all share it. It is 42 DIP — the design's header height,
	// and the band the traffic lights are centered in (see main.go).
	bandHeight float32 = 42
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
	composerBottomInset float32 = 14
	// inspectorHeaderHeight is the one header row every inspector page
	// shares, aligned with the chat header at the window's top edge.
	inspectorHeaderHeight float32 = 42
	// toolRailWidth is the chat pane's tool rail and the turn ruler below it:
	// one vertical column at the thread's right edge. The design's rail is 33
	// wide — 75% of the original 44, a 21 DIP glyph with 6 DIP of air on
	// either side.
	toolRailWidth float32 = 33
	// toolRailInset is that column's distance from the pane's edges.
	toolRailInset float32 = 10
	// toolRailMinHeight is the strip's shortest height: the chevron and the
	// tools at the rail's button size, with the rail's own gap and padding.
	// The bot page adds its board row.
	toolRailMinHeight float32 = 10*toolRailButtonSize + 9*toolRailGap + 2*toolRailPad
	// The rail keeps its 75% proportions: 21 DIP buttons with a 10 DIP
	// glyph, 4.5 DIP between them, 5 DIP padding (a 33 DIP column).
	toolRailButtonSize float32 = 21
	toolRailGap        float32 = 4.5
	toolRailPad        float32 = 5
	// chatSearchBarHeight is the search bar's one row; the ruler inside the
	// list subtracts it so it still starts under the rail when the bar is up.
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
var listRowExitTransition = ui.ElementTransition{
	Position: true,
	Duration: 180 * time.Millisecond,
	Ease:     ui.EaseOut,
	Exit:     &ui.Motion{Collapse: true, Opacity: 0},
}

// chipExitTransition collapses and fades removed attachment chips smoothly.
var chipExitTransition = ui.ElementTransition{
	Position: true,
	Duration: 160 * time.Millisecond,
	Ease:     ui.EaseOut,
	Exit:     &ui.Motion{Collapse: true, Opacity: 0, Scale: 0.9},
}

type listExitTrack struct {
	prevKeys []string
	until    time.Time
}

// listExitTransition enables Position animations only when at least one key in
// listID disappeared since the previous frame, so insertions and section moves
// lay out immediately while deletions smoothly collapse and slide siblings up.
func (a *App) listExitTransition(c *ui.Context, listID string, keys []string, base ui.ElementTransition) ui.ElementTransition {
	now := c.Now()
	if a.listExits == nil {
		a.listExits = make(map[string]*listExitTrack)
	}
	tr, ok := a.listExits[listID]
	if !ok {
		a.listExits[listID] = &listExitTrack{prevKeys: slices.Clone(keys)}
		return exitOnlyTransition(base)
	}
	if hasRemovedKey(tr.prevKeys, keys) {
		dur := base.ExitDuration
		if dur <= 0 {
			dur = base.Duration
		}
		tr.until = now.Add(dur)
	}
	tr.prevKeys = append(tr.prevKeys[:0], keys...)
	if now.Before(tr.until) {
		return base
	}
	return exitOnlyTransition(base)
}

func exitOnlyTransition(base ui.ElementTransition) ui.ElementTransition {
	t := base
	t.Position = false
	t.Size = false
	t.Width = false
	t.Height = false
	t.Colors = false
	t.Shadows = true
	return t
}

func hasRemovedKey(prev, cur []string) bool {
	if len(prev) == 0 {
		return false
	}
	if len(cur) == 0 {
		return true
	}
	for _, k := range prev {
		if !slices.Contains(cur, k) {
			return true
		}
	}
	return false
}

var (
	lightAppearance = appAppearance(ui.LightTheme())
	darkAppearance  = appAppearance(ui.DarkTheme())
)

// The design's palette: one sheet of paper in three depths, one hairline,
// and one ink. Colour is reserved for meaning — crimson only for something
// that runs or something that cannot be undone, jade only for what landed.
const (
	paperCanvas     = "#FDFDFC" // Radix Sand 1
	paperInspector  = "#F9F9F8" // Radix Sand 2
	paperSidebar    = "#F1F0EF" // Radix Sand 3
	sidebarPaper    = "#F9F9F8" // Radix Sand 2
	sandSubtle      = "#E9E8E6" // Radix Sand 4
	sandSelected    = "#E2E1DE" // Radix Sand 5
	sandRowSelected = "#F1F0EF" // Radix Sand 3
	inkPrimary      = "#21201C" // Radix Sand 12
	inkSecondary    = "#63635E" // Radix Sand 11
	inkTertiary     = "#8D8D86" // Radix Sand 9
	hairlineSand    = "#DAD9D6" // Radix Sand 6
	crimsonMuji     = "#CE2C31" // Radix Red 11
	jadeApple       = "#218358" // Radix Green 11
	amberWarn       = "#AB6400" // Radix Amber 11
)

// sidebarSelectedFill is the selected list row: the artboard's soft sand in
// the light appearance, and the theme's pressed surface in the dark one.
func sidebarSelectedFill(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.SurfacePressed
	}
	return ui.Hex(sandRowSelected)
}

// inkTertiaryColor is the muted ink one step lighter than TextMuted: ages,
// counts and shortcut glyphs sit on it and never compete with a sentence.
func inkTertiaryColor(t *ui.Theme) ui.Color {
	return t.TextMuted.Mix(t.Background, 0.45)
}

func unreadDotColor(t *ui.Theme) ui.Color {
	if t.Dark {
		return ui.Hex("#70B8FF")
	}
	return ui.Hex("#0D74CE")
}

// Keep the system font and native spacing, with a 13px control baseline.
func appAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.FontSize = 13
	if t.Dark {
		// The dark appearance keeps the roles rather than inverting them:
		// paper becomes graphite, the hairline stays one step above it, and
		// the ink action becomes the paper one.
		t.Background = ui.Hex("#111110") // Radix Sand 1
		t.Surface = ui.Hex("#191918")    // Radix Sand 2
		t.SurfaceHover = ui.Hex("#222221")
		t.SurfacePressed = ui.Hex("#2A2A28")
		t.Border = ui.Hex("#31312E")
		t.Text = ui.Hex("#EEEEEC") // Radix Sand 12
		t.TextMuted = ui.Hex("#B5B3AD")
		t.Accent = ui.Hex("#EEEEEC")
		t.AccentHover = ui.Hex("#B5B3AD")
		t.AccentPressed = ui.Hex("#7C7B74")
		t.AccentText = ui.Hex("#111110")
		t.Danger = ui.Hex("#FF9592")  // Radix Red 11
		t.Warning = ui.Hex("#FFCA16") // Radix Amber 11
		t.Success = ui.Hex("#3DD68C") // Radix Green 11
		t.Selection = ui.RGBA(238, 238, 236, 0.20)
		t.Focus = ui.RGBA(238, 238, 236, 0.28)
	} else {
		t.Background = ui.Hex(paperCanvas)
		t.Surface = ui.Hex(paperSidebar)
		t.SurfaceHover = ui.Hex(sandSubtle)
		t.SurfacePressed = ui.Hex(sandSelected)
		t.Border = ui.Hex(hairlineSand)
		t.Text = ui.Hex(inkPrimary)
		t.TextMuted = ui.Hex(inkSecondary)
		// The one action is ink, not a hue: the accent exists for focus and
		// for the selected tab's rule, and it is the same ink.
		t.Accent = ui.Hex(inkPrimary)
		t.AccentHover = ui.Hex(inkSecondary)
		t.AccentPressed = ui.Hex(inkTertiary)
		t.AccentText = ui.Hex(paperCanvas)
		t.Danger = ui.Hex(crimsonMuji)
		t.Warning = ui.Hex(amberWarn)
		t.Success = ui.Hex(jadeApple)
		t.Selection = ui.RGBA(31, 30, 28, 0.16)
		t.Focus = ui.RGBA(31, 30, 28, 0.20)
	}
	return &t
}

// inspectorSurface is the paper the right column is printed on: one step
// darker than the conversation, so a card (a memory entry, a commit patch, a
// command row) reads as a card without a border of its own.
func inspectorSurface(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.Surface
	}
	return ui.Hex(paperInspector)
}

// raisedSurface is the surface that sits above the page: white in the light
// appearance, and the theme's own surface in dark where it already reads
// raised against the background. A card on the inspector's paper uses it;
// so does the composer and the tool rail.
func raisedSurface(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.Surface
	}
	return ui.Hex(paperCanvas)
}

// chatGuideColor is the light neutral rule behind tool rows and worker
// events: a border faded toward the page so it guides without competing.
func chatGuideColor(t *ui.Theme) ui.Color {
	return t.Border.Mix(t.Background, 0.5)
}

// chatFailureSurface is the one tinted container in the transcript: a soft
// red card for a failed call. Everything else stays on the page.
func chatFailureSurface(t *ui.Theme) ui.Color {
	return t.Danger.Mix(t.Background, 0.93)
}

// Reserve a full layout pixel so a half-pixel stroke survives 1x snapping.
func hairline(c *ui.Context, color ui.Color, vertical bool) ui.Element {
	line := ui.Box(c).Shrink(0)
	if vertical {
		line.Width(1).FillHeight()
	} else {
		line.Height(1).FillWidth()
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
		t.Background = ui.Hex(sidebarPaper)
		t.Surface = ui.Hex(sidebarPaper)
	}
	// A selected sidebar row is the artboard's soft sand, never a hue.
	t.Accent, t.AccentText = sidebarSelectedFill(base), base.Text
	return &t
}
