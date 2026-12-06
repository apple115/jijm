package app

import (
	"math"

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
}

// openImagePreview shares the already decoded thumbnail with the overlay.
func (a *App) openImagePreview(src ui.ImageSource, label string) {
	if src == nil {
		return
	}
	a.imagePreview = imagePreviewState{
		open: true, src: src, label: label, zoom: 1,
		request: a.imagePreview.request + 1,
	}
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

func (p *imagePreviewState) input(ev ui.InputEvent, w, h float32) bool {
	switch ev.Kind {
	case ui.InputScroll:
		factor := float32(1)
		if ev.Precise {
			factor = float32(math.Exp(float64(min(120, max(-120, -ev.DY))) * 0.01))
		} else if ev.DY < 0 {
			factor = 1.25
		} else if ev.DY > 0 {
			factor = 0.8
		}
		p.zoomAt(w, h, ev.X, ev.Y, factor)
		return true
	case ui.InputZoom:
		p.zoomAt(w, h, ev.X, ev.Y, ev.Scale)
		return true
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		p.drag, p.lastX, p.lastY = true, ev.X, ev.Y
		p.downX, p.downY, p.moved = ev.X, ev.Y, false
		return true
	case ui.InputPointerMove:
		if !p.drag {
			return false
		}
		if !p.moved && (max(ev.X-p.downX, p.downX-ev.X) > imagePreviewClickSlop ||
			max(ev.Y-p.downY, p.downY-ev.Y) > imagePreviewClickSlop) {
			p.moved = true
		}
		p.x += ev.X - p.lastX
		p.y += ev.Y - p.lastY
		p.lastX, p.lastY = ev.X, ev.Y
		p.constrain(w, h)
		return true
	case ui.InputPointerUp:
		if !p.drag {
			return false
		}
		p.drag = false
		// A press that never moved is a click. On the picture it still only
		// takes focus; the letterboxed blank beside a fitted picture closes,
		// like the margin and the X.
		if !p.moved && !p.onImage(w, h, ev.X, ev.Y) {
			p.dismiss = true
		}
		return true
	}
	return false
}

// DialogBase owns Escape and focus restoration. The image viewport captures
// drags, including releases outside it; a click on the canvas beside a fitted
// picture closes, as do the margin and the X.
func (a *App) imagePreviewView(c *ui.Context) {
	p := &a.imagePreview
	if !p.open {
		p.src, p.label, p.loading, p.drag = nil, "", false, false
		return
	}
	t := c.Theme()
	w, h := c.Size()
	margin := min(t.Space(6), min(w, h)/4)
	vw, vh := max(1, w-2*margin), max(1, h-2*margin)
	ui.DialogBase(c, &p.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.6))
		panel.Fill().Padding(margin).OnClick(func() { p.open = false })
		if p.loading {
			ui.Box(c).Fill().Center().Children(func() { a.spinner(c, "image link loading", t.TextMuted) })
		} else if p.src != nil {
			p.constrain(vw, vh)
			viewport := ui.Box(c).Fill().Clip().Focusable().Label(p.label)
			viewport.HandleInput(func(ev ui.InputEvent) bool { return p.input(ev, vw, vh) })
			if p.dismiss {
				p.dismiss, p.open = false, false
			}
			if p.zoom > 1 {
				if p.drag {
					viewport.Cursor(ui.CursorGrabbing)
				} else {
					viewport.Cursor(ui.CursorGrab)
				}
			}
			viewport.Draw(func(painter *ui.Painter, r ui.Rect) {
				fw, fh := p.fitted(r.W, r.H)
				iw, ih := fw*p.zoom, fh*p.zoom
				picture := ui.Rect{X: r.X + (r.W-iw)/2 + p.x, Y: r.Y + (r.H-ih)/2 + p.y, W: iw, H: ih}
				painter.Clip(r, 0, func() { painter.Image(p.src, picture, ui.Contain) })
			})
		}
		ui.Box(c).Absolute().Top(8).Right(8).Children(func() {
			jui.IconButton(c, jui.IconEsc, "close image preview", "关闭图片 (Esc)", false, func() { p.open = false })
		})
	})
}

// previewableImage draws one chat picture so a click opens its preview.
// A nil source (a replayed placeholder) stays inert.
func (a *App) previewableImage(c *ui.Context, src ui.ImageSource, label string, draw func()) ui.Element {
	if src == nil {
		draw()
		return ui.Element{}
	}
	t := c.Theme()
	box := ui.Box(c).Padding(2).Radius(6).AlignSelf(ui.Start)
	box.Children(draw)
	if box.Hovered() {
		box.Background(t.SurfaceHover)
	}
	box.OnClick(func() { a.openImagePreview(src, label) })
	return box
}
