package app

import "github.com/egoist/mygo/ui"

const (
	chatContentWidth float32 = 560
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
	// toolRailWidth is the chat pane's floating tool card and the turn
	// ruler below it: one vertical column at the thread's right edge. The
	// design's rail is 44 wide — a 28 DIP glyph with 8 DIP of air on either
	// side, so the card floats at the seam instead of touching the pane's
	// border.
	toolRailWidth float32 = 44
	// toolRailInset is that column's distance from the pane's edges.
	toolRailInset float32 = 10
	// toolRailCardMinHeight is the floating strip's shortest height: the
	// collapse and dock rows plus the ten tools, 28 DIP each, six DIP
	// between them, and 7 DIP padding above and below (the 1 DIP border on
	// either side makes 44 wide). The bot page adds its board row.
	toolRailCardMinHeight float32 = 12*28 + 11*6 + 2*7
	// toolCardWidth is the floating card's expanded width: the 252 DIP
	// panel on the left and the 44 DIP tool strip on its right edge.
	toolCardWidth float32 = 296
	// toolCardContentWidth is the panel inside the card. Every inspector
	// page draws in this width; the card is never wide.
	toolCardContentWidth float32 = 252
	// toolCardMinPane is the narrowest chat pane that still gives the card
	// its own room. Below it the card floats over the conversation instead
	// of shrinking the message column.
	toolCardMinPane float32 = 900
	// toolCardCompactHeight is a workspace page's card height: a compact
	// floating card like the design's terminal, not a full-height column.
	// The page scrolls inside it; a short window clamps it further.
	toolCardCompactHeight float32 = 440
	// toolCardReserve is the horizontal room the expanded card needs in the
	// conversation: its width plus the inset it floats at.
	toolCardReserve = toolCardWidth + toolRailInset
	// chatSearchBarHeight is the search bar's one row; the ruler inside the
	// list subtracts it so it still starts under the card when the bar is up.
	chatSearchBarHeight float32 = 40
	// rowHeightList is one line of a list a person scans: a title, its data
	// and air above and below, matching the sidebar's own rows.
	rowHeightList float32 = 32
	// rowHeightDense is the same row in a picker read as a table — a file
	// tree, a command catalogue — where more lines matter more than air.
	rowHeightDense float32 = 28
)

var (
	lightAppearance = appAppearance(ui.LightTheme())
	darkAppearance  = appAppearance(ui.DarkTheme())
)

// The design's palette: one sheet of paper in three depths, one hairline,
// and one ink. Colour is reserved for meaning — crimson only for something
// that runs or something that cannot be undone, jade only for what landed.
const (
	paperCanvas    = "#FDFCFA" // canvas: the conversation, the terminal, the document
	paperInspector = "#F8F6F2" // inspector pages (memory, GitHub, Skills, Git)
	paperSidebar   = "#F4F2ED" // the sidebar's washi, and the face of a control
	sandSubtle     = "#EAE7E1" // hover, fields, segmented tracks
	sandSelected   = "#E5E2DA" // the selected row, the active rail glyph
	inkPrimary     = "#1F1E1C" // text, and the one filled action
	inkSecondary   = "#6E6A63" // secondary text, code output, hairline labels
	inkTertiary    = "#A39E95" // ages, counts, shortcuts
	hairlineSand   = "#E4E0D8" // every 1px rule
	crimsonMuji    = "#7F0019" // failure, and an action that cannot be undone
	jadeApple      = "#2E9E4F" // a green dot, an added line
	amberWarn      = "#8A5A00" // a warning that is not yet a failure
)

// inkTertiaryColor is the muted ink one step lighter than TextMuted: ages,
// counts and shortcut glyphs sit on it and never compete with a sentence.
func inkTertiaryColor(t *ui.Theme) ui.Color {
	return t.TextMuted.Mix(t.Background, 0.45)
}

// Keep the system font and native spacing, with a 13px control baseline.
func appAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.FontSize = 13
	if t.Dark {
		// The dark appearance keeps the roles rather than inverting them:
		// paper becomes graphite, the hairline stays one step above it, and
		// the ink action becomes the paper one.
		t.Background = ui.Hex("#131315")
		t.Surface = ui.Hex("#1B1B1E")
		t.SurfaceHover = ui.Hex("#242428")
		t.SurfacePressed = ui.Hex("#2D2D32")
		t.Border = ui.Hex("#2D2D32")
		t.Text = ui.Hex("#F1F1F3")
		t.TextMuted = ui.Hex("#A7A7AF")
		t.Accent = ui.Hex("#E8E5DE")
		t.AccentHover = ui.Hex("#D6D2C9")
		t.AccentPressed = ui.Hex("#C2BEB4")
		t.AccentText = ui.Hex("#17171A")
		t.Danger = ui.Hex("#EF7A70")
		t.Warning = ui.Hex("#E0B36A")
		t.Success = ui.Hex("#62C98F")
		t.Selection = ui.RGBA(232, 229, 222, 0.20)
		t.Focus = ui.RGBA(232, 229, 222, 0.28)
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
		t.AccentHover = ui.Hex("#3B3833")
		t.AccentPressed = ui.Hex("#4A463F")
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
// so does the composer and the floating tool rail.
func raisedSurface(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.Surface
	}
	return ui.Hex("#ffffff")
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
	// A selected sidebar row is one step of paper darker, never a hue.
	t.Accent, t.AccentText = base.SurfacePressed, base.Text
	return &t
}
