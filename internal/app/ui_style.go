package app

import "github.com/egoist/mygo/ui"

const (
	chatContentWidth float32 = 720
	// bandHeight is the window's own top band: the sidebar's first cell
	// with the traffic lights and the wordmark, and the toolbar beside it.
	bandHeight float32 = 52
	// The calm reading rhythm: a little more air than the dense variant,
	// enough that a long conversation keeps its structure at a glance.
	chatHeaderHeight           = bandHeight
	chatMessageGap     float32 = 22
	chatMessagePadding float32 = 28
	// inspectorHeaderHeight is the one header row every inspector page
	// shares, below the icon tabs.
	inspectorHeaderHeight float32 = 42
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
