package app

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const imagePreviewMaxZoom = 16

// A press that travels further than imagePreviewClickSlop is a pan, not a
// click on the canvas.
const imagePreviewClickSlop = 3

// imagePreviewState holds only decoded pixels and navigation state. Link
// loads use request to discard late answers after closing or opening another.
type imagePreviewState struct {
	open         bool
	src          ui.ImageSource
	label        string
	loading      bool
	request      uint64
	zoom         float32
	x, y         float32
	drag         bool
	lastX, lastY float32
	downX, downY float32
	moved        bool
	dismiss      bool
	origin       ui.Rect
	hasOrigin    bool
	openedAt     time.Time
}

// openImagePreview shares the already decoded thumbnail with the overlay.
func (a *App) openImagePreview(src ui.ImageSource, label string) {
	a.openImagePreviewAt(src, label, ui.Rect{})
}

func (a *App) openImagePreviewAt(src ui.ImageSource, label string, origin ui.Rect) {
	if src == nil {
		return
	}
	a.imagePreview = imagePreviewState{
		open: true, src: src, label: label, zoom: 1,
		request: a.imagePreview.request + 1,
		origin:  origin, hasOrigin: origin.W > 0 && origin.H > 0, openedAt: time.Now(),
	}
	a.bindBool(&a.imagePreview.open).Set(true)
	a.publishUI()
}

func (a *App) closeImagePreview() {
	p := &a.imagePreview
	p.open = false
	a.bindBool(&p.open).Set(false)
	a.publishUI()
}

func (p *imagePreviewState) fitted(w, h float32) (float32, float32) {
	return fitChatImage(p.src, w, h)
}

func (p *imagePreviewState) constrain(w, h float32) {
	fw, fh := p.fitted(w, h)
	bx, by := max(0, (fw*p.zoom-w)/2), max(0, (fh*p.zoom-h)/2)
	p.x = min(bx, max(-bx, p.x))
	p.y = min(by, max(-by, p.y))
}

// onImage reports whether a point in the viewport's local coordinates lands
// on the drawn picture rather than on the canvas beside it.
func (p *imagePreviewState) onImage(w, h, x, y float32) bool {
	fw, fh := p.fitted(w, h)
	iw, ih := fw*p.zoom, fh*p.zoom
	left, top := (w-iw)/2+p.x, (h-ih)/2+p.y
	return x >= left && x <= left+iw && y >= top && y <= top+ih
}

func (p *imagePreviewState) zoomAt(w, h, x, y, factor float32) {
	if factor <= 0 || math.IsNaN(float64(factor)) || math.IsInf(float64(factor), 0) {
		return
	}
	before := p.zoom
	p.zoom = min(imagePreviewMaxZoom, max(1, before*factor))
	ratio := p.zoom / before
	// Keep the pixel beneath the pointer fixed until an edge is reached.
	p.x = (p.x-(x-w/2))*ratio + x - w/2
	p.y = (p.y-(y-h/2))*ratio + y - h/2
	p.constrain(w, h)
}

// DialogBase owns Escape and focus restoration. The image viewport captures
// drags, including releases outside it; a click on the canvas beside a fitted
// picture closes, as do the margin and the X.
func (a *App) imagePreviewView() {
	c := ui.Current()
	t := c.Theme()
	p := &a.imagePreview
	open := a.bindBool(&p.open)
	loading := sel(a, func() bool { return a.imagePreview.loading })
	hasSrc := sel(a, func() bool { return a.imagePreview.src != nil })
	zoomed := sel(a, func() bool { return a.imagePreview.zoom > 1 })
	dragging := sel(a, func() bool { return a.imagePreview.drag })
	ui.Watch(open.Get, func(isOpen, wasOpen bool) {
		if isOpen || !wasOpen {
			return
		}
		p.src, p.label, p.loading = nil, "", false
		p.drag, p.dismiss, p.moved = false, false, false
	})
	size := c.Size()
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(s.RGBA(0, 0, 0, 0.6)))
		ui.Dynamic(func() {
			sz := size.Get()
			margin := min(t.Space(6), min(sz.Width, sz.Height)/4)
			vw, vh := max(1, sz.Width-2*margin), max(1, sz.Height-2*margin)
			panel.Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(margin), s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, ExitDuration: 120 * time.Millisecond})).OnClick(func() { a.closeImagePreview() })
			if loading.Get() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() { a.spinner("image link loading", s.Palette.TextMuted) })
				return
			}
			if !hasSrc.Get() {
				return
			}
			p.constrain(vw, vh)
			var viewport ui.Element
			viewport = ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip), s.Cursor(func() s.CursorShape {
				if !zoomed.Get() {
					return 0
				}
				if dragging.Get() {
					return s.CursorGrabbing
				}
				return s.CursorGrab
			})).Focusable().Label(p.label)
			viewport.OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button != 0 {
						return
					}
					p.drag, p.lastX, p.lastY = true, ev.X, ev.Y
					p.downX, p.downY, p.moved = ev.X, ev.Y, false
				case ui.PointerMove:
					if !p.drag {
						return
					}
					if !p.moved && (max(ev.X-p.downX, p.downX-ev.X) > imagePreviewClickSlop ||
						max(ev.Y-p.downY, p.downY-ev.Y) > imagePreviewClickSlop) {
						p.moved = true
					}
					p.x += ev.X - p.lastX
					p.y += ev.Y - p.lastY
					p.lastX, p.lastY = ev.X, ev.Y
					p.constrain(vw, vh)
				case ui.PointerRelease:
					if !p.drag {
						return
					}
					p.drag = false
					// A press that never moved is a click. On the picture it still only
					// takes focus; the letterboxed blank beside a fitted picture closes,
					// like the margin and the X.
					if !p.moved && !p.onImage(vw, vh, ev.X, ev.Y) {
						a.closeImagePreview()
						return
					}
				case ui.PointerCancel:
					p.drag = false
				}
				viewport.Repaint()
			})
			viewport.OnScroll(func(ev ui.ScrollEvent) bool {
				factor := float32(1)
				if ev.Precise {
					factor = float32(math.Exp(float64(min(120, max(-120, -ev.DY))) * 0.01))
				} else if ev.DY < 0 {
					factor = 1.25
				} else if ev.DY > 0 {
					factor = 0.8
				}
				p.zoomAt(vw, vh, ev.X, ev.Y, factor)
				viewport.Repaint()
				return true
			})
			viewport.OnPinch(func(pinch ui.Pinch) {
				p.zoomAt(vw, vh, pinch.X, pinch.Y, pinch.Scale)
				viewport.Repaint()
			})
			viewport.Draw(func(painter *ui.Painter, r ui.Rect) {
				if p.src == nil {
					return
				}
				fw, fh := p.fitted(r.W, r.H)
				iw, ih := fw*p.zoom, fh*p.zoom
				picture := ui.Rect{X: r.X + (r.W-iw)/2 + p.x, Y: r.Y + (r.H-ih)/2 + p.y, W: iw, H: ih}
				if p.hasOrigin {
					const grow = 320 * time.Millisecond
					elapsed := painter.Now().Sub(p.openedAt)
					if elapsed < grow {
						t := float32(elapsed) / float32(grow)
						t = 1 - (1-t)*(1-t)*(1-t)
						from := ui.Rect{X: p.origin.X - r.X, Y: p.origin.Y - r.Y, W: p.origin.W, H: p.origin.H}
						picture = ui.Rect{
							X: from.X + (picture.X-from.X)*t,
							Y: from.Y + (picture.Y-from.Y)*t,
							W: from.W + (picture.W-from.W)*t,
							H: from.H + (picture.H-from.H)*t,
						}
						painter.RepaintNext()
					}
				}
				painter.Clip(r, 0, func() { painter.Image(p.src, picture, ui.Contain) })
			})
		})
		ui.Box().Style(s.Position(s.Absolute), s.Top(8), s.Right(8)).Children(func() {
			jui.IconButton(jui.IconEsc, "close image preview", "关闭图片 (Esc)", false, a.closeImagePreview)
		})
	})
}

// previewableImage draws one chat picture so a click opens its preview.
// A nil source (a replayed placeholder) stays inert.
func (a *App) previewableImage(src ui.ImageSource, label string, draw func()) ui.Element {
	if src == nil {
		draw()
		return ui.Element{}
	}

	box := ui.Box().Style(s.Padding(2), s.Radius(6), s.AlignSelf(s.Start), s.Hover(s.Background(s.Palette.SurfaceHover)))
	box.Children(draw)
	box.OnClick(func() { a.openImagePreviewAt(src, label, box.Bounds()) })
	return box
}
