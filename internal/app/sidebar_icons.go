package app

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// The sidebar's icon language, direction A "墨线": one 24 unit grid, a 1.5
// DIP ink stroke, and one lighter second layer at 55% opacity. Every glyph is
// drawn in currentColor, so it follows Text or TextMuted and reads on both
// appearances. The hover frame only moves the part that the object itself
// would move; the runtime crossfades between the two parsed frames.
const (
	sidebarIconHoverDuration = 190 * time.Millisecond
	sidebarWorkingPeriod     = 1600 * time.Millisecond
)

type sidebarIconPart struct {
	art   string
	hover string // an SVG transform for the hover frame, empty for static
}

type sidebarIconFrames struct {
	rest, hover *ui.SVG
	restSource  string
	hoverSource string
}

func sbPath(d string) string { return sbPathW(d, 1.5) }

func sbPathW(d string, width float64) string {
	return fmt.Sprintf(`<path d="%s" fill="none" stroke="currentColor" stroke-width="%s" stroke-linecap="round" stroke-linejoin="round"/>`,
		d, sbNum(width))
}

// sbSub is the secondary ink: the same currentColor at 55% opacity, so a dark
// appearance gets a lighter copy of the same ink instead of a fixed gray.
func sbSub(d string) string { return sbSubW(d, 1.4) }

func sbSubW(d string, width float64) string {
	return fmt.Sprintf(`<path d="%s" fill="none" stroke="currentColor" stroke-opacity="0.55" stroke-width="%s" stroke-linecap="round" stroke-linejoin="round"/>`,
		d, sbNum(width))
}

func sbFill(d string) string {
	return fmt.Sprintf(`<path d="%s" fill="currentColor" stroke="none"/>`, d)
}

func sbCircle(cx, cy, r, width float64) string {
	return fmt.Sprintf(`<circle cx="%s" cy="%s" r="%s" fill="none" stroke="currentColor" stroke-width="%s"/>`,
		sbNum(cx), sbNum(cy), sbNum(r), sbNum(width))
}

func sbSubCircle(cx, cy, r, width float64) string {
	return fmt.Sprintf(`<circle cx="%s" cy="%s" r="%s" fill="none" stroke="currentColor" stroke-opacity="0.55" stroke-width="%s"/>`,
		sbNum(cx), sbNum(cy), sbNum(r), sbNum(width))
}

func sbFillCircle(cx, cy, r float64) string {
	return fmt.Sprintf(`<circle cx="%s" cy="%s" r="%s" fill="currentColor" stroke="none"/>`,
		sbNum(cx), sbNum(cy), sbNum(r))
}

func sbRect(x, y, w, h, r, width float64) string {
	return fmt.Sprintf(`<rect x="%s" y="%s" width="%s" height="%s" rx="%s" fill="none" stroke="currentColor" stroke-width="%s" stroke-linejoin="round"/>`,
		sbNum(x), sbNum(y), sbNum(w), sbNum(h), sbNum(r), sbNum(width))
}

func sbGroup(transform, inner string) string {
	if transform == "" {
		return inner
	}
	return `<g transform="` + transform + `">` + inner + `</g>`
}

func sbNum(v float64) string { return fmt.Sprintf("%g", v) }

func sbWrap(inner string) string {
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">` + inner + `</svg>`
}

func sbFrames(base string, parts ...sidebarIconPart) sidebarIconFrames {
	rest, hover := base, base
	for _, part := range parts {
		rest += part.art
		hover += sbGroup(part.hover, part.art)
	}
	return sidebarIconFrames{
		rest:        icon(sbWrap(rest)),
		hover:       icon(sbWrap(hover)),
		restSource:  rest,
		hoverSource: hover,
	}
}

func sbStillFrames(inner string) sidebarIconFrames {
	return sidebarIconFrames{rest: icon(sbWrap(inner)), hover: icon(sbWrap(inner)), restSource: inner, hoverSource: inner}
}

// Geometry copied from the chosen artboard (pages/directions/board.js,
// dir === "A"). The secondary layer is the board's SUB_A drawn as
// currentColor at 0.55 opacity.
const (
	sbBubble = "M4.8 4.5h14.4a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-6.6l-3.9 3.1a.7.7 0 0 1-1.1-.6v-2.5H4.8a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2z"

	sbCardFront = "M8.5 4.3h10.3a2 2 0 0 1 2 2v7.2a2 2 0 0 1-2 2H8.5a2 2 0 0 1-2-2V6.3a2 2 0 0 1 2-2z"
	sbCardBack  = "M6.6 8.8H5.6a2 2 0 0 0-2 2v6.6a2 2 0 0 0 2 2h9.1"

	sbSheet = "M6.2 3.6h7.9l4.7 4.7v12.1a2 2 0 0 1-2 2H6.2a2 2 0 0 1-2-2V5.6a2 2 0 0 1 2-2z"
	sbFold  = "M14.1 3.6v3.8a.9.9 0 0 0 .9.9h3.8"

	sbFlag = "M5.6 4.2h11.6a1.6 1.6 0 0 1 1.3 2.5l-3.9 5.3a1.6 1.6 0 0 1-1.3.6H5.6z"

	sbStamp = "M9.4 4h5.2a1.8 1.8 0 0 1 1.8 1.8v2.2h1.1a1 1 0 0 1 1 1v3.8H5.5V9a1 1 0 0 1 1-1h1.1V5.8A1.8 1.8 0 0 1 9.4 4z"
	sbBase  = "M4.2 15.6h15.6a1.2 1.2 0 0 1 1.2 1.2v1.4a1.2 1.2 0 0 1-1.2 1.2H4.2A1.2 1.2 0 0 1 3 18.2v-1.4a1.2 1.2 0 0 1 1.2-1.2z"

	sbCrack = "M14 6.2 10.5 9.4 13.9 11.9 10.7 14.6 13.2 17.8"

	sbPlug = "M8 8h8a2 2 0 0 1 2 2v2.4a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V10a2 2 0 0 1 2-2z"
)

var (
	// Section marks.
	sbSectionRuns = sbFrames("",
		sidebarIconPart{art: sbSubW("M3.2 12h17.6", 1.4)},
		sidebarIconPart{art: sbSubCircle(16.4, 12, 2.1, 1.4)},
		sidebarIconPart{art: sbFillCircle(7.6, 12, 2.1), hover: "translate(6.8 0)"},
	)
	sbSectionChats = sbFrames(sbPath(sbBubble),
		sidebarIconPart{art: sbSubW("M7 9.5h7.2", 1.2), hover: "translate(-0.7 1)"},
		sidebarIconPart{art: sbSubW("M7 12.8h4.6", 1.2), hover: "translate(0.8 0)"},
	)
	sbSectionProjects = sbFrames(sbSubW(sbCardBack, 1.4),
		sidebarIconPart{art: sbPath(sbCardFront), hover: "translate(1.4 -1.4)"},
	)
	// Bots is the project bot: antenna, rounded head, ears and eyes. The eyes
	// settle one step on hover, the same restrained motion as the other marks.
	sbSectionBots = sbFrames(sbPath("M12 8V4H8")+sbRect(4, 8, 16, 12, 2, 1.5),
		sidebarIconPart{art: sbSubW("M2 14h2M20 14h2", 1.4)},
		sidebarIconPart{
			art:   sbFillCircle(9, 13, 1.1) + sbFillCircle(15, 13, 1.1),
			hover: "translate(0 .9)",
		},
	)
	// New is one sheet with a folded corner; hover lifts the sheet.
	sbNew = sbFrames("",
		sidebarIconPart{art: sbPath(sbSheet) + sbSubW(sbFold, 1.3), hover: "translate(0 -0.9)"},
	)

	// Run states.
	sbWorking = sbFrames("",
		sidebarIconPart{
			art:   `<circle cx="12" cy="12" r="7.1" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-dasharray="31 13.6" transform="rotate(-90 12 12)"/>`,
			hover: "rotate(110 12 12)",
		},
		sidebarIconPart{art: sbFillCircle(12, 12, 1.7)},
	)
	sbQuestion = sbFrames(sbPath("M5.6 3.4v17.2"),
		sidebarIconPart{art: sbPath(sbFlag), hover: "rotate(4 5.6 7)"},
	)
	sbApproval = sbFrames(sbPath(sbBase),
		sidebarIconPart{art: sbPath(sbStamp), hover: "translate(0 2)"},
	)
	sbError = sbFrames(sbCircle(12, 12, 7.2, 1.5),
		sidebarIconPart{art: sbPath(sbCrack), hover: "translate(.6 0)"},
	)
	sbBlocked = sbFrames(sbSubW("M6.8 15.8 5.9 19.6", 1.5)+
		sbSubW("M17.2 15.8 18.1 19.6", 1.5)+
		sbRect(4, 12.6, 16, 3.2, 1.5, 1.5),
		sidebarIconPart{art: sbRect(4, 8.2, 16, 3.2, 1.5, 1.5), hover: "translate(.8 0)"},
	)
	sbDone = sbFrames(sbCircle(12, 12, 7.2, 1.5),
		sidebarIconPart{art: sbRect(8.6, 8.6, 6.8, 6.8, 1.6, 1.5), hover: "translate(1.68 1.68) scale(.86)"},
	)
	sbIdle = sbFrames(sbCircle(12, 12, 6.8, 1.5),
		sidebarIconPart{art: sbFillCircle(12, 12, 2.2), hover: "translate(-3.36 -3.36) scale(1.28)"},
	)

	// The local machine and the connection bar share one plug.
	sbPlugIcon = sbFrames(sbPathW(sbPlug, 1.4),
		sidebarIconPart{art: sbPathW("M9.6 8V4.8M14.4 8V4.8", 1.4), hover: "translate(0 -0.6)"},
	)
	sbPlugOffIcon = sbStillFrames(sbPathW(sbPlug, 1.4) +
		sbPathW("M9.6 8V4.8M14.4 8V4.8", 1.4) +
		sbPathW("M3.4 3.4 20.6 20.6", 1.5),
	)

	// Search is the one glyph added outside the artboard's 13; it keeps the
	// same keyline, stroke and two-layer ink. The inner reflection moves.
	sbSearch = sbFrames(sbCircle(10.8, 10.8, 6, 1.5)+
		sbPathW("M15.3 15.3 20.2 20.2", 1.5),
		sidebarIconPart{art: sbSubW("M8.1 11a3 3 0 0 1 2.7-3", 1.2), hover: "translate(.5 -.5)"},
	)
)

// sidebarRunStatusMark is the sidebar row's status mark. A run only earns a
// glyph while it is active or needs a person; finished and idle runs leave
// the slot empty, the same rule quiet chats follow. The run card inside the
// conversation still draws the full mapping, where "done" is worth naming.
func sidebarRunStatusMark(r Run) (sidebarIconFrames, bool) {
	switch r.Status {
	case "blocked":
		return sbBlocked, true
	case "error", "lost", "removed":
		return sbError, true
	default:
		return sidebarIconFrames{}, false
	}
}

func sidebarRunStatusIcon(r Run) sidebarIconFrames {
	switch r.Status {
	case "working":
		return sbWorking
	case "blocked":
		return sbBlocked
	case "done":
		return sbDone
	case "error", "lost", "removed":
		return sbError
	default:
		return sbIdle
	}
}

// sidebarGlyphLayers draws a two-frame glyph in a fixed cell. The rest and
// hover frames overlap exactly, so fading one in over the other never moves
// the row.
type sidebarGlyphLayers struct {
	box, rest, hover ui.Element
}

func sidebarGlyph(c *ui.Context, frames sidebarIconFrames, size, cell float32, color ui.Color,
	label, tip string) sidebarGlyphLayers {
	box := ui.Box(c).Width(cell).Height(cell).Shrink(0).Center()
	if label != "" {
		box.Label(label)
	}
	if tip != "" {
		box.Tooltip(tip)
	}
	offset := (cell - size) / 2
	var rest, hover ui.Element
	box.Children(func() {
		rest = ui.Icon(c, frames.rest).FontSize(size).TextColor(color).Absolute().Left(offset).Top(offset)
		hover = ui.Icon(c, frames.hover).FontSize(size).TextColor(color).Absolute().Left(offset).Top(offset).Opacity(0)
	})
	return sidebarGlyphLayers{box: box, rest: rest, hover: hover}
}

// fade plays the hover frame over the rest frame, 190ms ease-out. Reduce
// Motion snaps to the target, as Animate does for every motion.
func (g sidebarGlyphLayers) fade(owner ui.Element, key any, active bool) {
	p := owner.Animate(key, sidebarBool(active), sidebarIconHoverDuration)
	g.rest.Opacity(1 - p)
	g.hover.Opacity(p)
}

func sidebarBool(v bool) float32 {
	if v {
		return 1
	}
	return 0
}

// sidebarWorkingGlyph is the one looping glyph: the working ring turns
// slowly. It is a single frame, so the caller does not crossfade it.
func sidebarWorkingGlyph(c *ui.Context, frames sidebarIconFrames, size, cell float32, color ui.Color,
	label, tip string, key any) ui.Element {
	box := ui.Box(c).Width(cell).Height(cell).Shrink(0).Center()
	if label != "" {
		box.Label(label)
	}
	if tip != "" {
		box.Tooltip(tip)
	}
	box.Children(func() {
		ic := ui.Icon(c, frames.rest).FontSize(size).TextColor(color)
		if !c.Preferences().ReduceMotion {
			ic.Rotate(ic.Loop(key, sidebarWorkingPeriod, ui.Linear) * 360)
		}
	})
	return box
}

// sidebarIconButton is the sidebar's small icon action. Unlike iconButton it
// takes the glyph's size, so a 16 DIP "new" sits in a 22 DIP target, and its
// own hover plays the two frames.
func sidebarIconButton(c *ui.Context, frames sidebarIconFrames, size float32,
	label, tip string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	var glyph sidebarGlyphLayers
	b := ui.ButtonBase(c).Width(22).Height(22).Radius(5).Center().
		Label(label).Tooltip(tip).Disabled(disabled).Children(func() {
		glyph = sidebarGlyph(c, frames, size, size, t.TextMuted, "", "")
	})
	glyph.fade(b, "sidebar-icon", b.Hovered())
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
	return b
}

func sidebarStaticGlyph(c *ui.Context, frames sidebarIconFrames, size, cell float32,
	color ui.Color, label, tip string) ui.Element {
	box := ui.Box(c).Width(cell).Height(cell).Shrink(0).Center()
	if label != "" {
		box.Label(label)
	}
	if tip != "" {
		box.Tooltip(tip)
	}
	box.Children(func() { ui.Icon(c, frames.rest).FontSize(size).TextColor(color) })
	return box
}
