//go:build darwin && !ios

package screencast

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"
)

func TestCropCursorPNGTrimsTransparentPadding(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 56, 80))
	for y := 6; y < 46; y++ {
		for x := 6; x < 30; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	cropped, w, h, dx, dy, ok := cropCursorPNG(buf.Bytes())
	if !ok {
		t.Fatal("expected transparent padding to be trimmed")
	}
	if !bytes.HasPrefix(cropped, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatal("cropped cursor is not a PNG")
	}
	if w != 26 || h != 42 || dx != 5 || dy != 5 {
		t.Fatalf("crop = (%dx%d offset %d,%d), want (26x42 offset 5,5)", w, h, dx, dy)
	}
}

func TestReadCurrentCursorReturnsTransparentPNG(t *testing.T) {
	capAPI, err := loadCapture()
	if err != nil {
		t.Skipf("capture unavailable: %v", err)
	}
	shape, ok := readCurrentCursor(capAPI, 1)
	if !ok {
		t.Skip("currentSystemCursor unavailable in this environment")
	}
	if !bytes.HasPrefix(shape.PNG, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("cursor image is not PNG: magic=%x", shape.PNG[:min(8, len(shape.PNG))])
	}
	img, err := png.Decode(bytes.NewReader(shape.PNG))
	if err != nil {
		t.Fatalf("png.Decode cursor: %v", err)
	}
	// Corners of a tightly cropped arrow cursor should be transparent, not solid white JPEG background.
	b := img.Bounds()
	_, _, _, a := img.At(b.Max.X-1, b.Max.Y-1).RGBA()
	if a != 0 {
		t.Fatalf("expected transparent bottom-right corner on cursor PNG, got alpha=%d", a)
	}
}

func TestClickTrackerMultiClick(t *testing.T) {
	var tr clickTracker
	base := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	if got := tr.next(0, screenPoint{100, 100}, base); got != 1 {
		t.Fatalf("first click = %d, want 1", got)
	}
	if got := tr.next(0, screenPoint{102, 101}, base.Add(200*time.Millisecond)); got != 2 {
		t.Fatalf("second click within 4pt = %d, want 2", got)
	}
	if got := tr.next(0, screenPoint{101, 100}, base.Add(400*time.Millisecond)); got != 3 {
		t.Fatalf("third click within 4pt = %d, want 3", got)
	}
	if got := tr.next(0, screenPoint{101, 100}, base.Add(550*time.Millisecond)); got != 1 {
		t.Fatalf("fourth click resets to 1, got %d", got)
	}
	// Moving > 4pt resets click count.
	if got := tr.next(0, screenPoint{110, 100}, base.Add(650*time.Millisecond)); got != 1 {
		t.Fatalf("click >4pt away = %d, want 1", got)
	}
	// Exceeding double-click interval resets click count.
	if got := tr.next(0, screenPoint{110, 100}, base.Add(1300*time.Millisecond)); got != 1 {
		t.Fatalf("click after 500ms = %d, want 1", got)
	}
	// Different button resets click count.
	if got := tr.next(1, screenPoint{110, 100}, base.Add(1400*time.Millisecond)); got != 1 {
		t.Fatalf("right click after left click = %d, want 1", got)
	}
}
