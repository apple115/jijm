package app

import (
	"bytes"
	"image/png"
	"math"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

func navigationTester(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	path := writeTestPNG(t, t.TempDir(), "large.png", 1200, 800)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src, err := decodeImageBounded(data)
	if err != nil {
		t.Fatal(err)
	}
	a := New("")
	activeChat(t, a)
	a.draft = "keep this"
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("message"); err != nil {
		t.Fatal(err)
	}
	a.openImagePreview(src, "navigation picture")
	tt.Frame()
	return a, tt
}

func framePNG(t *testing.T, tt *ui.Tester) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPreviewWheelAndDragChangeRenderedPicture(t *testing.T) {
	a, tt := navigationTester(t)
	r, ok := tt.Find("navigation picture")
	if !ok {
		t.Fatal("viewport absent")
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	before := framePNG(t, tt)
	// At fit size dragging cannot move the picture or dismiss the dialog.
	tt.Press(ui.Point{X: cx, Y: cy}, 0)
	tt.MoveTo(ui.Point{X: cx + 80, Y: cy + 60})
	tt.Release(ui.Point{X: cx + 80, Y: cy + 60})
	if !a.imagePreview.open || a.imagePreview.x != 0 || a.imagePreview.y != 0 {
		t.Fatalf("fit drag: %+v", a.imagePreview)
	}
	tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -60, false, 0)
	zoomed := framePNG(t, tt)
	if !a.imagePreview.open || a.imagePreview.zoom <= 1 || bytes.Equal(before, zoomed) {
		t.Fatal("wheel did not enlarge the rendered image")
	}
	tt.Press(ui.Point{X: cx, Y: cy}, 0)
	tt.MoveTo(ui.Point{X: cx + 50, Y: cy + 40})
	tt.Release(ui.Point{X: cx + 50, Y: cy + 40})
	panned := framePNG(t, tt)
	if !a.imagePreview.open || a.imagePreview.x <= 0 || a.imagePreview.y <= 0 || bytes.Equal(zoomed, panned) {
		t.Fatalf("drag did not pan image: %+v", a.imagePreview)
	}
	// Clicking and wheel scrolling must never activate the margin's close.
	tt.ClickAt(ui.Point{X: cx, Y: cy})
	tt.Scroll(ui.Point{X: cx, Y: cy}, 0, -30)
	if !a.imagePreview.open {
		t.Fatal("picture interaction closed preview")
	}
	tt.Type("must not type")
	if a.draft != "keep this" {
		t.Fatal("preview leaked typing into composer")
	}
}

// The canvas around a fitted picture is blank: clicking it closes the
// preview, while clicking the picture itself never does.
func TestPreviewBlankClickDismisses(t *testing.T) {
	a, tt := navigationTester(t)
	r, ok := tt.Find("navigation picture")
	if !ok {
		t.Fatal("viewport absent")
	}
	fw, _ := a.imagePreview.fitted(r.W, r.H)
	if fw >= r.W {
		t.Fatalf("fixture has no blank gutter: picture %v viewport %v", fw, r.W)
	}
	src := a.imagePreview.src
	tt.ClickAt(ui.Point{X: r.X + 4, Y: r.Y + r.H/2})
	tt.Frame()
	if a.imagePreview.open {
		t.Fatal("clicking the blank canvas kept the preview open")
	}

	a.openImagePreview(src, "navigation picture")
	tt.Frame()
	if r, ok = tt.Find("navigation picture"); !ok {
		t.Fatal("preview did not reopen")
	}
	tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Frame()
	if !a.imagePreview.open {
		t.Fatal("clicking the picture itself closed the preview")
	}
}

func TestPreviewZoomLimitsDragEdgesAndResize(t *testing.T) {
	a, tt := navigationTester(t)
	r, _ := tt.Find("navigation picture")
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	for i := 0; i < 20; i++ {
		tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -60, false, 0)
	}
	if a.imagePreview.zoom != imagePreviewMaxZoom {
		t.Fatalf("max zoom = %v", a.imagePreview.zoom)
	}
	// Capture must follow the mouse outside the viewport and release there.
	tt.Press(ui.Point{X: cx, Y: cy}, 0)
	tt.MoveTo(ui.Point{X: 50000, Y: 50000})
	tt.Release(ui.Point{X: 50000, Y: 50000})
	p := &a.imagePreview
	if !p.open || p.drag {
		t.Fatal("release outside lost capture or dismissed preview")
	}
	fw, fh := p.fitted(r.W, r.H)
	if math.Abs(float64(p.x-(fw*p.zoom-r.W)/2)) > 1 || math.Abs(float64(p.y-(fh*p.zoom-r.H)/2)) > 1 {
		t.Fatalf("drag escaped image edges: %+v viewport=%+v", p, r)
	}
	tt.Resize(float32(760), float32(500))
	tt.Frame()
	resized, _ := tt.Find("navigation picture")
	fw, fh = p.fitted(resized.W, resized.H)
	if p.x > max(0, (fw*p.zoom-resized.W)/2)+1 || p.y > max(0, (fh*p.zoom-resized.H)/2)+1 {
		t.Fatal("resize left picture beyond bounds")
	}
	for i := 0; i < 20; i++ {
		tt.Wheel(ui.Point{X: 380, Y: 250}, 0, 60, false, 0)
	}
	if p.zoom != 1 || p.x != 0 || p.y != 0 || !p.open {
		t.Fatalf("minimum zoom did not restore fit: %+v", p)
	}
}

func TestPreviewZoomKeepsPixelUnderPointer(t *testing.T) {
	a, tt := navigationTester(t)
	r, _ := tt.Find("navigation picture")
	// This offset remains inside both pan bounds after a 2x pinch.
	x, y := r.X+r.W/2+80, r.Y+r.H/2+40
	tt.Pinch(ui.Point{X: x, Y: y}, 2)
	if math.Abs(float64(a.imagePreview.x+80)) > 1 || math.Abs(float64(a.imagePreview.y+40)) > 1 {
		t.Fatalf("zoom moved pointer's pixel: %+v", a.imagePreview)
	}
}

func TestPreviewCloseRestoresActualFocusAndReopenFits(t *testing.T) {
	for _, method := range []string{"escape", "button", "margin"} {
		t.Run(method, func(t *testing.T) {
			a, tt := navigationTester(t)
			src := a.imagePreview.src
			closeBefore, ok := tt.Find("close image preview")
			if !ok {
				t.Fatal("preview close button absent")
			}
			tt.Wheel(ui.Point{X: 550, Y: 360}, 0, -60, false, 0)
			tt.Press(ui.Point{X: 550, Y: 360}, 0)
			tt.MoveTo(ui.Point{X: 580, Y: 380})
			tt.Release(ui.Point{X: 580, Y: 380})
			closeAfter, ok := tt.Find("close image preview")
			if !ok || closeAfter != closeBefore {
				t.Fatalf("navigation moved close button: before=%+v after=%+v", closeBefore, closeAfter)
			}
			switch method {
			case "escape":
				tt.Key(0, ui.KeyEscape)
			case "button":
				tt.ClickAt(ui.Point{X: closeBefore.X + closeBefore.W/2, Y: closeBefore.Y + closeBefore.H/2})
			case "margin":
				tt.ClickAt(ui.Point{X: 4, Y: 4})
			}
			tt.Frame()
			if a.imagePreview.open || a.imagePreview.src != nil {
				t.Fatal("close kept overlay/pixels alive")
			}
			if !tt.Focused("message") {
				t.Fatal("dialog did not restore composer's existing focus")
			}
			tt.Type(" more")
			if a.draft != "keep this more" {
				t.Fatalf("restored focus cannot type: %q", a.draft)
			}
			a.openImagePreview(src, "navigation picture")
			tt.Frame()
			if a.imagePreview.zoom != 1 || a.imagePreview.x != 0 || a.imagePreview.y != 0 || a.imagePreview.drag {
				t.Fatalf("reopen did not reset navigation: %+v", a.imagePreview)
			}
		})
	}
}
