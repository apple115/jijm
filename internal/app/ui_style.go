package app

import "github.com/egoist/mygo/ui"

const (
	chatContentWidth float32 = 720
	// bandHeight is the window's one top row: the sidebar's first cell with
	// the traffic lights and the wordmark, the chat header, and the tool
	// pane's header all share it.
	bandHeight float32 = 36
	// The calm reading rhythm: a little more air than the dense variant,
	// enough that a long conversation keeps its structure at a glance.
	chatHeaderHeight           = bandHeight
	chatMessageGap     float32 = 22
	chatMessagePadding float32 = 28
	// Machine events hang behind a light guide, inset from the message
	// column so they read as subordinate log output.
	chatGuideWidth float32 = 2
	chatGuideInset float32 = 12
	// composerBottomInset is the air under the composer block: the input and
	// its capability line are the last thing in the chat column, so they
	// keep this much room from the window's bottom edge.
	composerBottomInset float32 = 12
	// inspectorHeaderHeight is the one header row every inspector page
	// shares, aligned with the chat header at the window's top edge.
	inspectorHeaderHeight float32 = 36
	// toolRailWidth is the chat pane's floating tool card and the turn
	// ruler below it: one vertical column at the thread's right edge.
	toolRailWidth float32 = 30
	// toolRailInset is that column's distance from the pane's edges.
	toolRailInset float32 = 10
	// toolRailCardHeight is the floating card's height: ten tools plus the
	// collapse row, 22 DIP each, one DIP between them, and 4 DIP padding
	// above and below. The turn ruler starts below it in the same column.
	toolRailCardHeight float32 = 11*22 + 10*1 + 2*4
	// chatSearchBarHeight is the search bar's one row; the ruler inside the
	// list subtracts it so it still starts under the card when the bar is up.
	chatSearchBarHeight float32 = 40
)

var (
	lightAppearance = appAppearance(ui.LightTheme())
	darkAppearance  = appAppearance(ui.DarkTheme())
)

// Keep the system font and native spacing, with a 13px control baseline.
func appAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.FontSize = 13
	if t.Dark {
		t.Background = ui.Hex("#1c1c1e")
		t.Surface = ui.Hex("#242426")
		t.SurfaceHover = ui.Hex("#303033")
		t.SurfacePressed = ui.Hex("#3b3b3f")
		t.Border = ui.Hex("#363639")
		t.Text = ui.Hex("#e8e8ea")
		t.TextMuted = ui.Hex("#a0a0a7")
		t.Accent = ui.Hex("#8caaf0")
		t.AccentText = ui.Hex("#171a22")
		t.Focus = ui.RGBA(140, 170, 240, 0.35)
	} else {
		t.Background = ui.Hex("#fdfdfc")
		t.Surface = ui.Hex("#f3f3f1")
		t.SurfaceHover = ui.Hex("#eaeae8")
		t.SurfacePressed = ui.Hex("#dfdfdd")
		t.Border = ui.Hex("#e2e2df")
		t.Text = ui.Hex("#29292c")
		t.TextMuted = ui.Hex("#75757c")
		t.Accent = ui.Hex("#496dc0")
		t.AccentHover = ui.Hex("#3f60ad")
		t.AccentPressed = ui.Hex("#355398")
		t.Focus = ui.RGBA(73, 109, 192, 0.3)
	}
	return &t
}

// raisedSurface is the surface that sits above the page: white in the light
// appearance, and the theme's own surface in dark where it already reads
// raised against the background.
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
	t.Accent, t.AccentText = base.SurfaceHover, base.Text
	return &t
}
