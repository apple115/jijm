package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"math"
	"strings"
	"testing"

	"jijm/internal/computer"
)

func TestComputerToolViewZoomAndMove(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	mirrorComputerTool(t, a, "42")
	fake.emit(computerTestFrame(1280, 720, 1))
	ctx := context.Background()
	p := &a.computer

	payload, err := a.computerTool(ctx, "zoom_in", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1.5 || p.panX != 0 || p.panY != 0 {
		t.Fatalf("default zoom = %v, pan = (%v, %v), want 1.5 centered", p.zoom, p.panX, p.panY)
	}
	text, _ := payload["text"].(string)
	if !strings.Contains(text, "1.50x") || !strings.Contains(text, "Screenshot crop") {
		t.Fatalf("zoom text = %q", text)
	}

	// A full-frame anchor zooms about that point, and a large factor stops
	// at the maximum.
	if _, err := a.computerTool(ctx, "zoom_in", map[string]any{"x": 0.0, "y": 0.0, "factor": 2.0}); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 3 {
		t.Fatalf("anchored zoom = %v, want 3", p.zoom)
	}
	if _, err := a.computerTool(ctx, "zoom_in", map[string]any{"factor": 100.0}); err != nil {
		t.Fatal(err)
	}
	if p.zoom != computerMaxZoom {
		t.Fatalf("max zoom = %v", p.zoom)
	}

	for name, args := range map[string]map[string]any{
		"zero factor":     {"factor": 0.0},
		"negative factor": {"factor": -1.0},
		"x out of range":  {"x": 1.5, "y": 0.5},
		"x without y":     {"x": 0.5},
	} {
		if _, err := a.computerTool(ctx, "zoom_in", args); err == nil {
			t.Fatalf("%s: no error", name)
		}
	}

	if _, err := a.computerTool(ctx, "zoom_out", map[string]any{"factor": 100.0}); err != nil {
		t.Fatal(err)
	}
	if p.zoom != 1 || p.panX != 0 || p.panY != 0 {
		t.Fatalf("zoom out to fit = %v, pan = (%v, %v)", p.zoom, p.panX, p.panY)
	}

	if _, err := a.computerTool(ctx, "zoom_in", map[string]any{"factor": 2.0}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.computerTool(ctx, "move", map[string]any{"dx": 0.1, "dy": 0.1}); err != nil {
		t.Fatal(err)
	}
	// Positive dx moves the view right, so the picture shifts left by 10%
	// of its drawn (zoomed) width.
	if absFloat(float64(p.panX)+256) > 1e-3 || absFloat(float64(p.panY)+144) > 1e-3 {
		t.Fatalf("move pan = (%v, %v), want (-256, -144)", p.panX, p.panY)
	}

	if _, err := a.computerTool(ctx, "move", map[string]any{"dx": 10.0, "dy": 10.0}); err != nil {
		t.Fatal(err)
	}
	if p.panX != -640 || p.panY != -360 {
		t.Fatalf("far move = (%v, %v), want the (-640, -360) edge", p.panX, p.panY)
	}
	if _, err := a.computerTool(ctx, "move", map[string]any{"dx": -10.0, "dy": -10.0}); err != nil {
		t.Fatal(err)
	}
	if p.panX != 640 || p.panY != 360 {
		t.Fatalf("opposite far move = (%v, %v), want the (640, 360) edge", p.panX, p.panY)
	}

	for name, args := range map[string]map[string]any{
		"missing dx": {"dy": 0.0},
		"missing dy": {"dx": 0.0},
		"dx string":  {"dx": "0.1", "dy": 0.0},
	} {
		if _, err := a.computerTool(ctx, "move", args); err == nil {
			t.Fatalf("%s: no error", name)
		}
	}

	// Switching the mirrored window resets the shared view, so the next
	// tool call starts again at fit.
	if _, err := a.computerTool(ctx, "zoom_in", map[string]any{"factor": 2.0}); err != nil {
		t.Fatal(err)
	}
	mirrorComputerTool(t, a, "43")
	if p.zoom != 1 || p.panX != 0 || p.panY != 0 {
		t.Fatalf("switching windows kept the view: %v, (%v, %v)", p.zoom, p.panX, p.panY)
	}
}

func TestComputerToolViewNeedsMirrorButNotInputOwner(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	ctx := context.Background()
	for op, args := range map[string]map[string]any{
		"zoom_in":  nil,
		"zoom_out": nil,
		"move":     {"dx": 0.1, "dy": 0.0},
	} {
		if _, err := a.computerTool(ctx, op, args); !errors.Is(err, computer.ErrNoWindow) {
			t.Fatalf("%s before mirror err = %v, want ErrNoWindow", op, err)
		}
	}

	mirrorComputerTool(t, a, "42")
	fake.emit(computerTestFrame(8, 8, 1))
	// View operations are not input: another chat's ownership does not
	// refuse them, exactly as with screenshot and mirror.
	a.computer.ownerChatID = "other"
	for op, args := range map[string]map[string]any{
		"zoom_in":  nil,
		"zoom_out": nil,
		"move":     {"dx": 0.1, "dy": 0.0},
	} {
		if _, err := a.computerToolFor("this-chat", "other", ctx, op, args); err != nil {
			t.Fatalf("%s for a non-owner chat: %v", op, err)
		}
	}
}

func TestComputerVisibleFrameCrop(t *testing.T) {
	const width, height = 8, 8
	pix := make([]byte, 4*width*height)
	for y := range height {
		for x := range width {
			o := 4 * (y*width + x)
			pix[o], pix[o+1], pix[o+2], pix[o+3] = byte(x), byte(y), byte(x+y), 255
		}
	}
	view := computerViewState{zoom: 1, boxW: width, boxH: height, frameW: width, frameH: height}
	out, crop := computerVisibleFrame(pix, width, height, view)
	if crop != image.Rect(0, 0, width, height) || &out[0] != &pix[0] {
		t.Fatalf("fit crop = %v, want the untouched %dx%d frame", crop, width, height)
	}

	view.zoom = 2
	out, crop = computerVisibleFrame(pix, width, height, view)
	if crop != image.Rect(2, 2, 6, 6) {
		t.Fatalf("zoomed crop = %v, want (2,2)-(6,6)", crop)
	}
	// The centered 2x view starts at source pixel (2, 2).
	if out[0] != 2 || out[1] != 2 || out[2] != 4 {
		t.Fatalf("zoomed first pixel = %v, want source (2, 2)", out[:3])
	}

	// At 2x, positive dx 0.25 moves the view right by a quarter frame, so
	// the crop starts halfway across the source.
	view.panX = -4
	out, crop = computerVisibleFrame(pix, width, height, view)
	if crop != image.Rect(4, 2, 8, 6) {
		t.Fatalf("panned crop = %v, want (4,2)-(8,6)", crop)
	}
	if out[0] != 4 || out[1] != 2 || out[2] != 6 {
		t.Fatalf("panned first pixel = %v, want source (4, 2)", out[:3])
	}

	x, y, vw, vh := view.computerVisibleRect()
	if math.Abs(x-0.5) > 1e-6 || math.Abs(y-0.25) > 1e-6 ||
		math.Abs(vw-0.5) > 1e-6 || math.Abs(vh-0.5) > 1e-6 {
		t.Fatalf("visible rect = (%v, %v, %v, %v)", x, y, vw, vh)
	}
}

func TestComputerToolScreenshotReturnsVisibleView(t *testing.T) {
	a, fake := newComputerToolHarness(t)
	mirrorComputerTool(t, a, "42")
	fake.emit(computerTestFrame(8, 8, 1))
	ctx := context.Background()

	bounds := func(op string, args map[string]any, wantCrop string) (int, int) {
		t.Helper()
		payload, err := a.computerTool(ctx, op, args)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := payload["text"].(string)
		if wantCrop != "" && !strings.Contains(text, wantCrop) {
			t.Fatalf("%s text = %q, want %q", op, text, wantCrop)
		}
		data, ok := payload["data"].(string)
		if !ok || payload["media_type"] != "image/png" {
			t.Fatalf("%s did not return a PNG", op)
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			t.Fatal(err)
		}
		config, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return config.Width, config.Height
	}

	if w, h := bounds("screenshot", nil, ""); w != 8 || h != 8 {
		t.Fatalf("fit screenshot = %dx%d, want the full 8x8 frame", w, h)
	}
	if w, h := bounds("zoom_in", map[string]any{"factor": 2.0}, "(0.250000, 0.250000, 0.500000, 0.500000)"); w != 4 || h != 4 {
		t.Fatalf("2x zoom result = %dx%d, want a 4x4 visible view", w, h)
	}
	if w, h := bounds("screenshot", nil, "(0.250000, 0.250000, 0.500000, 0.500000)"); w != 4 || h != 4 {
		t.Fatalf("2x screenshot = %dx%d, want a 4x4 visible view", w, h)
	}
	if _, err := a.computerTool(ctx, "move", map[string]any{"dx": 0.25, "dy": 0.0}); err != nil {
		t.Fatal(err)
	}
	if w, h := bounds("screenshot", nil, "(0.500000, 0.250000, 0.500000, 0.500000)"); w != 4 || h != 4 {
		t.Fatalf("panned screenshot = %dx%d, want a 4x4 visible view", w, h)
	}
	if w, h := bounds("zoom_out", map[string]any{"factor": 8.0}, "1.00x"); w != 8 || h != 8 {
		t.Fatalf("reset zoom result = %dx%d, want the full 8x8 frame", w, h)
	}
	if w, h := bounds("screenshot", nil, ""); w != 8 || h != 8 {
		t.Fatalf("reset screenshot = %dx%d, want the full 8x8 frame", w, h)
	}
}
