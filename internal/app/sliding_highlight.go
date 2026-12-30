package app

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

var slidingHighlightAnimation = ui.Animation{
	Spring: ui.SpringOptions{Duration: 280 * time.Millisecond},
}

type slidingHighlightRow struct {
	el  ui.Element
	gen uint64
}

type slidingListHighlight struct {
	id        string
	activeKey func() string

	rows       map[string]slidingHighlightRow
	gen        uint64
	container  ui.Element
	x, y, w, h *ui.Animated
	opacity    *ui.Animated
	placed     bool
	visible    bool
	shownKey   string
	target     ui.Rect
}

func newSlidingListHighlight(id string, activeKey func() string) *slidingListHighlight {
	h := &slidingListHighlight{
		id:        id,
		activeKey: activeKey,
		rows:      make(map[string]slidingHighlightRow),
		x:         ui.NewAnimated(0, slidingHighlightAnimation),
		y:         ui.NewAnimated(0, slidingHighlightAnimation),
		w:         ui.NewAnimated(0, slidingHighlightAnimation),
		h:         ui.NewAnimated(0, slidingHighlightAnimation),
		opacity:   ui.NewAnimated(0, ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut, NonMotion: true}),
	}
	ui.AfterFrame(h.sync)
	return h
}

func (h *slidingListHighlight) begin() {
	clear(h.rows)
	h.gen++
}

func (h *slidingListHighlight) register(key string, el ui.Element) {
	if key == "" {
		return
	}
	h.rows[key] = slidingHighlightRow{el: el, gen: h.gen}
}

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
			s.Radius(jui.RadiusSM),
			s.Background(func() s.Color { return sidebarActiveFill(ui.Current().Theme()) }), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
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

		c := h.container.Bounds()
		r := row.el.Bounds()
		if r.W > 0 && r.H > 0 && c.H > 0 {
			h.moveTo(key, ui.Rect{X: r.X - c.X, Y: r.Y - c.Y, W: r.W, H: r.H})
			return
		}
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
	if a.assets.activeID != "" {
		return ""
	}
	return chatHighlightKey(a.activeChatID)
}
