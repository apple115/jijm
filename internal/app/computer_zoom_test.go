package app

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// openComputerMirror starts mirroring window 42 and hands the panel its
// first frame, so the picture and its zoom capsule exist.
func openComputerMirror(t *testing.T) (*App, *fakeComputerBackend, *ui.Tester) {
	t.Helper()
	a, fake, _ := newComputerPanelHarness(t)
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("computer window 42"); err != nil {
		t.Fatal(err)
	}
	fake.emit(computerTestFrame(1280, 720, 1))
	tt.Frame()
	if a.computer.bitmap == nil {
		t.Fatal("the first frame did not reach the mirror")
	}
	return a, fake, tt
}

func pictureContentPoint(p *computerPanelState, w, h, x, y float32) (float64, float64) {
	r := p.computerPictureRect(w, h)
	return float64((x - r.X) / r.W), float64((y - r.Y) / r.H)
}

func mirrorCenter(t *testing.T, tt *ui.Tester) (float32, float32) {
	t.Helper()
	r, ok := tt.Find("computer mirror")
	if !ok {
		t.Fatal("mirror missing")
	}
	return r.X + r.W/2, r.Y + r.H/2
}

func TestComputerZoomAnchorsPointerAndClampsEdges(t *testing.T) {
	const w, h float32 = 400, 300
	p := computerPanelState{computerViewport: computerViewport{frameW: 1280, frameH: 720, zoom: 1}}

	// Pinching at (100, 100) keeps the picture pixel under the pointer
	// until an edge stops it; here the pan stays inside the edges.
	beforeX, beforeY := pictureContentPoint(&p, w, h, 100, 100)
	p.computerZoomAt(w, h, 100, 100, 2)
	if p.zoom != 2 {
		t.Fatalf("zoom = %v", p.zoom)
	}
	afterX, afterY := pictureContentPoint(&p, w, h, 100, 100)
	if math.Abs(afterX-beforeX) > 1e-5 || math.Abs(afterY-beforeY) > 1e-5 {
		t.Fatalf("anchored point moved from (%v, %v) to (%v, %v)", beforeX, beforeY, afterX, afterY)
	}

	// Panning past every edge stops with the picture's edge at the
	// viewport's, and never shows black inside it.
	fit := computerFitRect(w, h, p.frameW, p.frameH)
	wantX, wantY := (fit.W*p.zoom-w)/2, (fit.H*p.zoom-h)/2
	p.panX, p.panY = 1000, -1000
	p.computerConstrain(w, h)
	if p.panX != wantX || p.panY != -wantY {
		t.Fatalf("clamp = (%v, %v), want (%v, %v)", p.panX, p.panY, wantX, -wantY)
	}
	p.panX, p.panY = -1000, 1000
	p.computerConstrain(w, h)
	if p.panX != -wantX || p.panY != wantY {
		t.Fatalf("clamp = (%v, %v), want (%v, %v)", p.panX, p.panY, -wantX, wantY)
	}

	// An axis whose zoomed picture is still smaller than the box stays
	// centered, whatever pan it was given.
	p.frameW, p.frameH, p.zoom = 1280, 720, 2
	p.panX, p.panY = 50, 50
	p.computerConstrain(w, 600)
	if p.panX != 50 || p.panY != 0 {
		t.Fatalf("centered axis panned: (%v, %v)", p.panX, p.panY)
	}

	// A new capture size re-clamps the pan without resetting the zoom.
	p.frameW, p.frameH, p.zoom = 800, 600, 4
	p.panX, p.panY = 1000, -1000
	p.computerConstrain(w, h)
	newFit := computerFitRect(w, h, p.frameW, p.frameH)
	if p.zoom != 4 {
		t.Fatalf("frame change reset the zoom to %v", p.zoom)
	}
	if p.panX != (newFit.W*p.zoom-w)/2 || p.panY != -(newFit.H*p.zoom-h)/2 {
		t.Fatalf("frame change pan = (%v, %v)", p.panX, p.panY)
	}
}

func TestComputerNormalizedPointUnderZoomAndPan(t *testing.T) {
	const w, h float32 = 400, 300
	p := computerPanelState{computerViewport: computerViewport{frameW: 1280, frameH: 720, zoom: 2, panX: 100, panY: 50}}
	picture := p.computerPictureRect(w, h)
	if picture.W != 800 || picture.H != 450 || picture.X != -100 || picture.Y != -25 {
		t.Fatalf("picture = %+v", picture)
	}
	nx, ny, ok := computerNormalizedPoint(picture, 0, 0)
	if !ok || math.Abs(nx-0.125) > 1e-5 || math.Abs(ny-1.0/18) > 1e-5 {
		t.Fatalf("point = (%v, %v, %v)", nx, ny, ok)
	}

	// At fit, the letterbox swallows input; so does the bar above a
	// picture that still letterboxes vertically while zoomed.
	p = computerPanelState{computerViewport: computerViewport{frameW: 1280, frameH: 720, zoom: 1}}
	if _, _, ok := computerNormalizedPoint(p.computerPictureRect(w, h), 200, 10); ok {
		t.Fatal("letterbox accepted a point")
	}
	p.zoom = 1.2
	p.computerConstrain(w, 600)
	if _, _, ok := computerNormalizedPoint(p.computerPictureRect(w, 600), 200, 100); ok {
		t.Fatal("letterbox above a zoomed picture accepted a point")
	}
	if !computerPointInBox(ui.Rect{W: w, H: 600}, 200, 100) {
		t.Fatal("the point is inside the mirror box")
	}
}

func TestComputerPinchAndCommandScrollZoom(t *testing.T) {
	a, fake, tt := openComputerMirror(t)
	mirror, ok := tt.Find("computer mirror")
	if !ok {
		t.Fatal("mirror missing")
	}
	p := &a.computer
	fit := computerFitRect(mirror.W, mirror.H, 1280, 720)
	// Offset the pointer along an axis the zoomed picture overflows, so
	// no edge clamps it, and keep the other centered.
	lx, ly := fit.X+fit.W/2, fit.Y+fit.H/2
	if absFloat(float64(fit.W-mirror.W)) < 0.5 {
		lx = fit.X + fit.W*0.3
	}
	if absFloat(float64(fit.H-mirror.H)) < 0.5 {
		ly = fit.Y + fit.H*0.35
	}
	px, py := mirror.X+lx, mirror.Y+ly
	beforeX, beforeY := pictureContentPoint(p, mirror.W, mirror.H, lx, ly)

	tt.Pinch(px, py, 2)
	tt.Frame()
	if p.zoom < 1.99 || p.zoom > 2.01 {
		t.Fatalf("pinch zoom = %v", p.zoom)
	}
	afterX, afterY := pictureContentPoint(p, mirror.W, mirror.H, lx, ly)
	if math.Abs(afterX-beforeX) > 1e-3 || math.Abs(afterY-beforeY) > 1e-3 {
		t.Fatalf("pinch anchor moved from (%v, %v) to (%v, %v)", beforeX, beforeY, afterX, afterY)
	}

	// Pinching far past the limit stops at 8x.
	tt.Pinch(px, py, 100)
	tt.Frame()
	if p.zoom != computerMaxZoom {
		t.Fatalf("max zoom = %v", p.zoom)
	}
	if err := tt.Click("computer zoom reset"); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1 || p.panX != 0 || p.panY != 0 {
		t.Fatalf("reset = %v, (%v, %v)", p.zoom, p.panX, p.panY)
	}

	// Command-scroll zooms without forwarding; one notch is 1.25, and a
	// precise scroll follows the exponent as the image preview does.
	precise := ui.InputEvent{Kind: ui.InputScroll, X: lx, Y: ly, DY: -10, Precise: true, Mods: ui.Super}
	if !a.computerInput(precise) {
		t.Fatal("command-scroll was not taken")
	}
	if math.Abs(float64(p.zoom)-math.Exp(0.1)) > 1e-4 {
		t.Fatalf("precise zoom = %v", p.zoom)
	}
	a.computerResetView()
	notch := ui.InputEvent{Kind: ui.InputScroll, X: lx, Y: ly, DY: -1, Mods: ui.Super}
	if !a.computerInput(notch) || p.zoom != 1.25 {
		t.Fatalf("notch zoom = %v", p.zoom)
	}
	if err := tt.Click("computer zoom reset"); err != nil {
		t.Fatal(err)
	}
	if _, scrolls, _, _ := fake.inputs(); len(scrolls) != 0 {
		t.Fatalf("command-scroll reached the window: %+v", scrolls)
	}
	if p.zoom != 1 {
		t.Fatalf("reset zoom = %v", p.zoom)
	}

	// A plain scroll still goes to the mirrored window and leaves the
	// zoom alone.
	tt.Scroll(px, py, 20, 10)
	_, scrolls, _, _ := fake.inputs()
	if len(scrolls) != 1 || scrolls[0].id != 42 {
		t.Fatalf("plain scroll = %+v", scrolls)
	}
	if p.zoom != 1 {
		t.Fatalf("plain scroll changed zoom to %v", p.zoom)
	}
}

func TestComputerPanDragAndClickThreshold(t *testing.T) {
	a, fake, tt := openComputerMirror(t)
	mirror, _ := tt.Find("computer mirror")
	cx, cy := mirror.X+mirror.W/2, mirror.Y+mirror.H/2
	p := &a.computer

	tt.Pinch(cx, cy, 2)
	tt.Frame()
	if p.zoom != 2 || p.panX != 0 || p.panY != 0 {
		t.Fatalf("zoom = %v, pan = (%v, %v)", p.zoom, p.panX, p.panY)
	}
	fit := computerFitRect(mirror.W, mirror.H, 1280, 720)
	bx, by := max(0, (fit.W*p.zoom-mirror.W)/2), max(0, (fit.H*p.zoom-mirror.H)/2)

	// Pressing at zoom > 1 does not click yet; a drag past 3 DIP pans
	// and releases without a click.
	tt.Press(cx, cy)
	tt.Frame()
	if clicks, _, _, _ := fake.inputs(); len(clicks) != 0 {
		t.Fatalf("press clicked: %+v", clicks)
	}
	tt.Move(cx+40, cy+30)
	tt.Frame()
	if p.panX != min(bx, 40) || p.panY != min(by, 30) {
		t.Fatalf("pan = (%v, %v), bounds (%v, %v)", p.panX, p.panY, bx, by)
	}
	tt.Release(cx+40, cy+30)
	tt.Frame()
	if clicks, _, _, _ := fake.inputs(); len(clicks) != 0 {
		t.Fatalf("pan clicked: %+v", clicks)
	}
	if p.drag {
		t.Fatal("release left the press in flight")
	}

	// A press that stays within the slop is a click at the press point.
	tt.Advance(700 * time.Millisecond)
	tt.Press(cx, cy)
	tt.Move(cx+1, cy+1)
	tt.Release(cx+1, cy+1)
	clicks, _, _, _ := fake.inputs()
	if len(clicks) != 1 {
		t.Fatalf("click after slop = %+v", clicks)
	}
	lx, ly := cx-mirror.X, cy-mirror.Y
	picture := p.computerPictureRect(mirror.W, mirror.H)
	wantX := float64((lx - picture.X) / picture.W)
	wantY := float64((ly - picture.Y) / picture.H)
	if absFloat(clicks[0].x-wantX) > 1e-4 || absFloat(clicks[0].y-wantY) > 1e-4 {
		t.Fatalf("click = (%v, %v), want (%v, %v); view=%+v picture=%+v mirror=%+v zoom=%v pan=(%v, %v)",
			clicks[0].x, clicks[0].y, wantX, wantY, p.view, picture, mirror, p.zoom, p.panX, p.panY)
	}
	if clicks[0].button != "left" || clicks[0].clicks != 1 {
		t.Fatalf("click = %+v", clicks[0])
	}

	// Dragging far stops at the picture's edge.
	tt.Press(cx, cy)
	tt.Move(cx+5000, cy+5000)
	tt.Release(cx+5000, cy+5000)
	if p.panX != bx || p.panY != by {
		t.Fatalf("far drag = (%v, %v), bounds (%v, %v)", p.panX, p.panY, bx, by)
	}

	// A new capture size re-clamps the same zoom and pan; it does not
	// reset the view.
	fake.emit(computerTestFrame(720, 1280, 2))
	tt.Frame()
	if p.zoom != 2 {
		t.Fatalf("frame change reset the zoom to %v", p.zoom)
	}
	portrait := computerFitRect(mirror.W, mirror.H, 720, 1280)
	limitX, limitY := max(0, (portrait.W*p.zoom-mirror.W)/2), max(0, (portrait.H*p.zoom-mirror.H)/2)
	if p.panX != min(limitX, max(-limitX, bx)) || p.panY != min(limitY, max(-limitY, by)) {
		t.Fatalf("frame change pan = (%v, %v), bounds (%v, %v)", p.panX, p.panY, limitX, limitY)
	}
}

func TestComputerZoomControlNeverClicksTheWindow(t *testing.T) {
	a, fake, tt := openComputerMirror(t)
	p := &a.computer
	if _, ok := tt.Find("computer zoom in"); !ok {
		t.Fatalf("zoom capsule missing: %v", tt.Texts())
	}
	if err := tt.Click("computer zoom in"); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1.25 {
		t.Fatalf("zoom in = %v", p.zoom)
	}
	if err := tt.Click("computer zoom out"); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1 {
		t.Fatalf("zoom out = %v", p.zoom)
	}
	// Zoomed, the percentage resets to the fitted view, centered.
	cx, cy := mirrorCenter(t, tt)
	tt.Pinch(cx, cy, 3)
	tt.Frame()
	if p.zoom != 3 {
		t.Fatalf("pinch = %v", p.zoom)
	}
	tt.Press(cx, cy)
	tt.Move(cx+200, cy+100)
	tt.Release(cx+200, cy+100)
	if err := tt.Click("computer zoom reset"); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1 || p.panX != 0 || p.panY != 0 {
		t.Fatalf("reset = %v, (%v, %v)", p.zoom, p.panX, p.panY)
	}
	if clicks, _, _, _ := fake.inputs(); len(clicks) != 0 {
		t.Fatalf("the zoom capsule clicked the window: %+v", clicks)
	}
}

func TestComputerZoomResetsWhenTheWindowChanges(t *testing.T) {
	a, fake, tt := openComputerMirror(t)
	p := &a.computer
	cx, cy := mirrorCenter(t, tt)
	tt.Pinch(cx, cy, 2)
	tt.Frame()
	if p.zoom != 2 {
		t.Fatalf("zoom = %v", p.zoom)
	}
	tt.Press(cx, cy)
	tt.Move(cx+30, cy+20)
	tt.Release(cx+30, cy+20)
	if p.panX == 0 && p.panY == 0 {
		t.Fatal("drag did not pan")
	}

	if err := tt.Click("computer window picker"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("computer window 43"); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1 || p.panX != 0 || p.panY != 0 || p.drag {
		t.Fatalf("switching windows kept the view: %+v", p)
	}
	if _, ok := tt.Find("computer zoom in"); ok {
		t.Fatal("the capsule outlived its picture")
	}

	// Stop resets too.
	fake.emit(computerTestFrame(1280, 720, 2))
	tt.Frame()
	tt.Pinch(cx, cy, 2)
	tt.Frame()
	if err := tt.Click("stop computer mirror"); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1 || p.panX != 0 || p.panY != 0 {
		t.Fatalf("stop kept the view: %+v", p)
	}
}
