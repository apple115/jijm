//go:build darwin

package native

import (
	"math"
	"testing"
	"time"
)

func TestPollInterval(t *testing.T) {
	tests := []struct {
		name string
		fps  int
		want time.Duration
	}{
		{"zero falls back to default", 0, 100 * time.Millisecond},
		{"negative falls back to default", -5, 100 * time.Millisecond},
		{"one frame per second", 1, time.Second},
		{"five frames per second", 5, 200 * time.Millisecond},
		{"default frame rate", 10, 100 * time.Millisecond},
		{"twenty frames per second at the floor", 20, minPollInterval},
		{"sixty frames per second clamped", 60, minPollInterval},
		{"huge frame rate clamped", math.MaxInt, minPollInterval},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pollInterval(test.fps); got != test.want {
				t.Fatalf("pollInterval(%d) = %v, want %v", test.fps, got, test.want)
			}
		})
	}
}

func TestCaptureStateSingleFlight(t *testing.T) {
	state := newCaptureState(func(Frame) {}, 10)
	if state.interval != 100*time.Millisecond {
		t.Fatalf("interval = %v, want 100ms", state.interval)
	}
	if !state.beginCapture() {
		t.Fatal("first capture did not claim the slot")
	}
	if state.beginCapture() {
		t.Fatal("second capture claimed a busy slot")
	}
	state.endCapture()
	if !state.beginCapture() {
		t.Fatal("slot was not released")
	}
	state.endCapture()
}

func TestCopyPlane(t *testing.T) {
	// 2 rows of 3 bytes with two bytes of row padding.
	src := []byte{
		1, 2, 3, 0xEE, 0xEE,
		4, 5, 6, 0xEE, 0xEE,
	}
	got, ok := copyPlane(src, 5, 2, 3)
	if !ok {
		t.Fatal("copy failed")
	}
	if len(got) != 10 {
		t.Fatalf("length = %d, want 10", len(got))
	}
	for y, want := range [][]byte{{1, 2, 3}, {4, 5, 6}} {
		row := got[y*5 : y*5+3]
		for i := range want {
			if row[i] != want[i] {
				t.Fatalf("row %d byte %d = %d, want %d (got % x)", y, i, row[i], want[i], got)
			}
		}
	}
	// The fresh buffer starts zeroed, so padding carries nothing from src.
	for _, i := range []int{3, 4, 8, 9} {
		if got[i] != 0 {
			t.Fatalf("padding byte %d = %d, want 0", i, got[i])
		}
	}
}

// mapFrameStatus is a test double for a sample attachment dictionary.
type mapFrameStatus map[string]any

func (m mapFrameStatus) FrameStatus() (int64, bool) {
	switch value := m[scFrameInfoStatusKey].(type) {
	case int64:
		return value, true
	case int:
		return int64(value), true
	default:
		return 0, false
	}
}

func TestFrameStatusAllowed(t *testing.T) {
	tests := []struct {
		name   string
		values frameStatusValues
		want   bool
	}{
		{"missing attachment", mapFrameStatus{}, true},
		{"nil attachment", nil, true},
		{"complete", mapFrameStatus{scFrameInfoStatusKey: scFrameStatusComplete}, true},
		{"idle", mapFrameStatus{scFrameInfoStatusKey: scFrameStatusIdle}, false},
		{"blank", mapFrameStatus{scFrameInfoStatusKey: scFrameStatusBlank}, false},
		{"suspended", mapFrameStatus{scFrameInfoStatusKey: scFrameStatusSuspended}, false},
		{"started", mapFrameStatus{scFrameInfoStatusKey: scFrameStatusStarted}, true},
		{"stopped", mapFrameStatus{scFrameInfoStatusKey: scFrameStatusStopped}, false},
		{"unknown status", mapFrameStatus{scFrameInfoStatusKey: int64(42)}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := frameStatusAllowed(test.values); got != test.want {
				t.Fatalf("frameStatusAllowed(%v) = %v, want %v", test.values, got, test.want)
			}
		})
	}
}

func TestFrameStatusKeyResolves(t *testing.T) {
	// dlopen/dlsym needs no Screen Recording permission; only live capture does.
	if key := scFrameStatusKey(); key == 0 {
		t.Fatal("SCStreamFrameInfoStatus key did not resolve")
	}
}

func TestNormalizePixelScale(t *testing.T) {
	tests := []struct {
		name  string
		scale float32
		want  float64
	}{
		{"one x display", 1, 1},
		{"retina display", 2, 2},
		{"fractional scale kept", 1.5, 1.5},
		{"tiny positive scale kept", 0.5, 0.5},
		{"zero falls back", 0, 1},
		{"negative falls back", -2, 1},
		{"NaN falls back", float32(math.NaN()), 1},
		{"positive infinity falls back", float32(math.Inf(1)), 1},
		{"negative infinity falls back", float32(math.Inf(-1)), 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizePixelScale(test.scale); got != test.want {
				t.Fatalf("normalizePixelScale(%v) = %v, want %v", test.scale, got, test.want)
			}
		})
	}
}

func TestStreamSize(t *testing.T) {
	tests := []struct {
		name             string
		windowW, windowH float64
		scale            float64
		maxWidth         int
		wantW, wantH     int
	}{
		{"retina width capped", 2560, 1410, 2, 1280, 1280, 705},
		{"retina window at point size capped", 924, 650, 2, 1280, 1280, 900},
		{"already within max width", 800, 600, 1, 1280, 800, 600},
		{"point size capped", 2560, 1410, 1, 1280, 1280, 705},
		{"fractional aspect kept", 3000, 1000, 1, 1280, 1280, 427},
		{"zero scale falls back", 800, 600, 0, 1280, 800, 600},
		{"negative scale falls back", 800, 600, -2, 1280, 800, 600},
		{"NaN scale falls back", 800, 600, math.NaN(), 1280, 800, 600},
		{"positive infinity scale falls back", 800, 600, math.Inf(1), 1280, 800, 600},
		{"negative infinity scale falls back", 800, 600, math.Inf(-1), 1280, 800, 600},
		{"tiny scale falls back", 100, 50, 0.01, 1280, 100, 50},
		{"fallback clamped to max width", 2560, 1410, math.NaN(), 1280, 1280, 705},
		{"fallback height floored", 4000, 20, 0.001, 1280, 1280, 16},
		{"degenerate window", 0, 0, 1, 1280, 16, 16},
		{"2x2 window never yields 2x2", 2, 2, 1, 1280, 16, 16},
		{"small window below stream minimum", 8, 8, 1, 1280, 16, 16},
		{"minimum stream side kept", 16, 16, 1, 1280, 16, 16},
		{"default max width", 2000, 1000, 1, 0, 1280, 640},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotW, gotH := streamSize(test.windowW, test.windowH, test.scale, test.maxWidth)
			if gotW != test.wantW || gotH != test.wantH {
				t.Fatalf("streamSize(%v, %v, %v, %d) = %dx%d, want %dx%d",
					test.windowW, test.windowH, test.scale, test.maxWidth,
					gotW, gotH, test.wantW, test.wantH)
			}
		})
	}
}

func TestCopyPlaneRejectsBadGeometry(t *testing.T) {
	valid := make([]byte, 16)
	tests := []struct {
		name                   string
		rows, rowBytes, stride int
		src                    []byte
	}{
		{"zero rows", 0, 4, 8, valid},
		{"zero row bytes", 2, 0, 8, valid},
		{"zero stride", 2, 4, 0, valid},
		{"short stride", 2, 4, 2, valid},
		{"short buffer", 2, 4, 8, valid[:15]},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, ok := copyPlane(test.src, test.stride, test.rows, test.rowBytes); ok {
				t.Fatal("invalid geometry was accepted")
			}
		})
	}
}
