package remotedesktop

import (
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestShmBufferRoundTripAndCleanup(t *testing.T) {
	shm, err := CreateShmBuffer(128, 64)
	if err != nil {
		t.Fatalf("CreateShmBuffer: %v", err)
	}
	path := shm.Path()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat shm: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 shm perm, got %o", perm)
	}

	w, h, stride := 64, 32, 64*4
	bgra := make([]byte, stride*h)
	// Write a known BGRA pixel at (5, 7)
	off := 7*stride + 5*4
	bgra[off+0] = 0x11
	bgra[off+1] = 0x22
	bgra[off+2] = 0x33
	bgra[off+3] = 0xFF

	if err := shm.WriteFrame(bgra, w, h, stride, DirtyRect{X: 4, Y: 6, W: 4, H: 4}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	pixels, hdr, err := shm.FrontPixels()
	if err != nil {
		t.Fatalf("FrontPixels: %v", err)
	}
	if hdr.Width != w || hdr.Height != h || hdr.FrameSeq != 1 || hdr.Dirty != (DirtyRect{X: 4, Y: 6, W: 4, H: 4}) {
		t.Fatalf("unexpected header: %+v", hdr)
	}
	if pixels[off+0] != 0x11 || pixels[off+1] != 0x22 || pixels[off+2] != 0x33 {
		t.Fatalf("pixel mismatch: %x %x %x", pixels[off+0], pixels[off+1], pixels[off+2])
	}

	if err := shm.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected shm file removed after Close, err=%v", err)
	}
}

func TestMapPointerFitAndNative(t *testing.T) {
	// 16:9 remote inside square 1000x1000 view: vertical letterbox of 218.75 top/bottom
	rx, ry, inside := MapPointer(500, 500, 1000, 1000, 1920, 1080, ScaleFit)
	if !inside || rx < 955 || rx > 965 || ry < 535 || ry > 545 {
		t.Fatalf("center fit mismatch: (%d,%d) inside=%v", rx, ry, inside)
	}
	// Click inside top letterbox bar should clamp to y=0 and report inside=false
	_, ry, inside = MapPointer(500, 10, 1000, 1000, 1920, 1080, ScaleFit)
	if inside || ry != 0 {
		t.Fatalf("letterbox clamp mismatch: y=%d inside=%v", ry, inside)
	}
	// Native mode stretches across full box
	rx, ry, inside = MapPointer(0, 0, 1000, 1000, 1920, 1080, ScaleNative)
	if !inside || rx != 0 || ry != 0 {
		t.Fatalf("native origin mismatch: (%d,%d) inside=%v", rx, ry, inside)
	}
}

func TestMapKeyEvent(t *testing.T) {
	m, ok := MapKeyEvent(ui.KeyEvent{Code: ui.CodeKeyA, Key: ui.KeyA})
	if !ok || m.Scancode != 0x1E || m.Extended || m.Keysym != 'a' {
		t.Fatalf("unexpected mapping for A: %+v ok=%v", m, ok)
	}
	m, ok = MapKeyEvent(ui.KeyEvent{Code: ui.CodeKeyA, Key: ui.KeyA, Mods: ui.Shift})
	if !ok || m.Keysym != 'A' {
		t.Fatalf("unexpected mapping for Shift+A: %+v ok=%v", m, ok)
	}
	m, ok = MapKeyEvent(ui.KeyEvent{Code: ui.CodeArrowUp, Key: ui.KeyUp})
	if !ok || m.Scancode != 0x48 || !m.Extended || m.Keysym != 0xFF52 {
		t.Fatalf("unexpected mapping for ArrowUp: %+v ok=%v", m, ok)
	}
}

func TestBitmapPresenterConvertsBGRAtoRGBA(t *testing.T) {
	p := newBitmapPresenter()
	defer p.Close()
	bgra := []byte{0xAA, 0xBB, 0xCC, 0xFF, 0x01, 0x02, 0x03, 0xFF}
	p.PresentBGRA(bgra, 2, 1, 8, DirtyRect{X: 0, Y: 0, W: 2, H: 1})
	w, h := p.FrameSize()
	if w != 2 || h != 1 || p.FallbackBitmap() == nil {
		t.Fatalf("unexpected bitmap presenter state: %dx%d bmp=%v", w, h, p.FallbackBitmap())
	}
	if p.rgba.Pix[0] != 0xCC || p.rgba.Pix[1] != 0xBB || p.rgba.Pix[2] != 0xAA {
		t.Fatalf("BGRA->RGBA swap failed: %x %x %x", p.rgba.Pix[0], p.rgba.Pix[1], p.rgba.Pix[2])
	}
}
