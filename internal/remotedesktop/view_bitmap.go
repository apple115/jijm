package remotedesktop

import (
	"image"
	"sync"

	"github.com/egoist/mygo/ui"
)

type bitmapPresenter struct {
	mu      sync.Mutex
	closed  bool
	rgba    *image.RGBA
	bitmap  *ui.Bitmap
	w, h    int
	mode    ScaleMode
	onFrame func()
}

func newBitmapPresenter() *bitmapPresenter {
	return &bitmapPresenter{mode: ScaleFit}
}

func (p *bitmapPresenter) NativeView() uintptr { return 0 }

func (p *bitmapPresenter) SetScaleMode(mode ScaleMode) {
	p.mu.Lock()
	p.mode = mode
	p.mu.Unlock()
}

func (p *bitmapPresenter) SetBackingScale(float64) {}

func (p *bitmapPresenter) FrameSize() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.w, p.h
}

func (p *bitmapPresenter) FallbackBitmap() *ui.Bitmap {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bitmap
}

func (p *bitmapPresenter) PresentBGRA(src []byte, w, h, stride int, dirty DirtyRect) {
	if w <= 0 || h <= 0 || stride < w*4 || len(src) < stride*h {
		return
	}
	dirty = dirty.Clamp(w, h)
	if dirty.Empty() {
		dirty = DirtyRect{X: 0, Y: 0, W: w, H: h}
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if p.rgba == nil || p.w != w || p.h != h {
		p.rgba = image.NewRGBA(image.Rect(0, 0, w, h))
		p.w, p.h = w, h
		dirty = DirtyRect{X: 0, Y: 0, W: w, H: h}
	}
	dst := p.rgba.Pix
	dstStride := p.rgba.Stride
	for y := dirty.Y; y < dirty.Y+dirty.H; y++ {
		sRow := src[y*stride : y*stride+w*4]
		dRow := dst[y*dstStride : y*dstStride+w*4]
		for x := dirty.X; x < dirty.X+dirty.W; x++ {
			i := x * 4
			dRow[i+0] = sRow[i+2] // R
			dRow[i+1] = sRow[i+1] // G
			dRow[i+2] = sRow[i+0] // B
			dRow[i+3] = 0xFF      // A
		}
	}
	p.bitmap = ui.NewBitmap(p.rgba)
	cb := p.onFrame
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (p *bitmapPresenter) Close() {
	p.mu.Lock()
	p.closed = true
	p.rgba = nil
	p.bitmap = nil
	p.mu.Unlock()
}
