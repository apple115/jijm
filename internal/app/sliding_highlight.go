package app

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// slidingHighlightAnimation is a critically damped spring: the highlight
// arrives quickly without overshooting, and retargeting mid-flight keeps its
// velocity, so rapid clicks glide from where the highlight currently is.
var slidingHighlightAnimation = ui.Animation{
	Spring: ui.SpringOptions{Duration: 280 * time.Millisecond},
}

type slidingHighlightRow struct {
	el  ui.Element
	gen uint64
}

// slidingListHighlight is the single moving selection background of one
// list. Rows register themselves while the list rebuilds; after layout it
// glides to the active row instead of each row toggling its own highlight.
type slidingListHighlight struct {
	id        string
	theme     *ui.Theme
	activeKey func() string
	// holdHidden keeps the highlight where it last was while the active row
	// is temporarily absent from the list (for example, its project folded),
	// then moves it to the row once it returns.
	holdHidden bool

	rows       map[string]slidingHighlightRow
	prevKeys   map[string]bool
	gen        uint64
	container  ui.Element
	x, y, w, h *ui.Animated
	opacity    *ui.Animated
	placed     bool
	visible    bool
	shownKey   string
	target     ui.Rect
}

func newSlidingListHighlight(id string, t *ui.Theme, activeKey func() string, holdHidden bool) *slidingListHighlight {
	h := &slidingListHighlight{
		id:         id,
		theme:      t,
		activeKey:  activeKey,
		holdHidden: holdHidden,
		rows:       make(map[string]slidingHighlightRow),
		prevKeys:   make(map[string]bool),
		x:          ui.NewAnimated(0, slidingHighlightAnimation),
		y:          ui.NewAnimated(0, slidingHighlightAnimation),
		w:          ui.NewAnimated(0, slidingHighlightAnimation),
		h:          ui.NewAnimated(0, slidingHighlightAnimation),
		opacity:    ui.NewAnimated(0, ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut, NonMotion: true}),
	}
	ui.AfterFrame(h.sync)
	return h
}

// begin starts a rebuilt list: rows registered after this belong to the new
// build, while the previous build's keys tell a temporarily hidden row from
// a list the active item never belonged to.
func (h *slidingListHighlight) begin() {
	clear(h.prevKeys)
	for key := range h.rows {
		h.prevKeys[key] = true
	}
	clear(h.rows)
	h.gen++
}

func (h *slidingListHighlight) register(key string, el ui.Element) {
	if key == "" {
		return
	}
	h.rows[key] = slidingHighlightRow{el: el, gen: h.gen}
}

// unregister drops a row that left the list, keeping the highlight where it
// last showed while the active row is hidden or moving away.
func (h *slidingListHighlight) unregister(key string, el ui.Element) {
	if row, ok := h.rows[key]; ok && row.el == el {
		delete(h.rows, key)
	}
}

func (h *slidingListHighlight) setContainer(el ui.Element) {
	h.container = el
}

func (h *slidingListHighlight) box() ui.Element {
	return ui.Box().Label("list highlight "+h.id).
		Style(
			s.Position(s.Absolute),
			s.Left(func() float32 { return h.x.Get() }),
			s.Top(func() float32 { return h.y.Get() }),
			s.Width(func() float32 { return h.w.Get() }),
			s.Height(func() float32 { return h.h.Get() }),
			s.Radius(8),
			sidebarActiveRow(h.theme),
			s.ZIndex(-1),
			ui.LiveOpacity(h.opacity),
		).
		PassThrough(true).
		AccessHidden(true)
}

func (h *slidingListHighlight) sync() {
	key := ""
	if h.activeKey != nil {
		key = h.activeKey()
	}
	if row, ok := h.rows[key]; ok && row.gen == h.gen && h.container.Bounds().W > 0 {
		// Bounds is where the row shows: the pill covers the shown row while
		// it slides, rather than jumping ahead to where it will settle.
		c := h.container.Bounds()
		r := row.el.Bounds()
		if r.W > 0 && r.H > 0 && c.H > 0 {
			h.moveTo(key, ui.Rect{X: r.X - c.X, Y: r.Y - c.Y, W: r.W, H: r.H})
			return
		}
	}
	if h.visible && h.holdHidden && (key == h.shownKey || h.prevKeys[key]) {
		return
	}
	if h.visible {
		h.visible = false
		h.opacity.Set(0)
	}
}

func (h *slidingListHighlight) moveTo(key string, target ui.Rect) {
	if !h.visible || !h.placed {
		h.x.Jump(target.X)
		h.y.Jump(target.Y)
		h.w.Jump(target.W)
		h.h.Jump(target.H)
		h.target = target
		h.shownKey = key
		h.placed = true
		h.visible = true
		h.opacity.Jump(1)
		return
	}
	if key == h.shownKey && sameHighlightRect(h.target, target) {
		return
	}
	h.target = target
	h.shownKey = key
	h.x.Set(target.X)
	h.y.Set(target.Y)
	h.w.Set(target.W)
	h.h.Set(target.H)
}

func sameHighlightRect(a, b ui.Rect) bool {
	const eps float32 = 0.01
	return math.Abs(float64(a.X-b.X)) < float64(eps) &&
		math.Abs(float64(a.Y-b.Y)) < float64(eps) &&
		math.Abs(float64(a.W-b.W)) < float64(eps) &&
		math.Abs(float64(a.H-b.H)) < float64(eps)
}

func chatHighlightKey(id string) string {
	if id == "" {
		return ""
	}
	return "chat:" + id
}

func (a *App) activeChatHighlightKey() string {
	return chatHighlightKey(a.activeChatID)
}
