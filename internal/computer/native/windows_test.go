//go:build darwin

package native

import "testing"

// mapWindowValues is a test double for a CFDictionary-backed record.
type mapWindowValues map[string]any

func (m mapWindowValues) String(key string) string {
	value, _ := m[key].(string)
	return value
}

func (m mapWindowValues) Number(key string) (float64, bool) {
	switch value := m[key].(type) {
	case float64:
		return value, true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	case uint32:
		return float64(value), true
	default:
		return 0, false
	}
}

func (m mapWindowValues) Bool(key string) bool {
	value, _ := m[key].(bool)
	return value
}

func (m mapWindowValues) Bounds(key string) (x, y, w, h float64) {
	sub, ok := m[key].(mapWindowValues)
	if !ok {
		return 0, 0, 0, 0
	}
	x, _ = sub.Number("X")
	y, _ = sub.Number("Y")
	w, _ = sub.Number("Width")
	h, _ = sub.Number("Height")
	return x, y, w, h
}

func sampleWindow() mapWindowValues {
	return mapWindowValues{
		keyWindowNumber:   float64(4242),
		keyWindowOwnerPID: float64(777),
		keyWindowOwner:    "TestApp",
		keyWindowName:     "A Window",
		keyWindowLayer:    float64(0),
		keyWindowOnscreen: true,
		keyWindowBounds: mapWindowValues{
			"X":      float64(10),
			"Y":      float64(20),
			"Width":  float64(800),
			"Height": float64(600),
		},
	}
}

func TestParseWindowRecord(t *testing.T) {
	raw, ok := parseWindowRecord(sampleWindow())
	if !ok {
		t.Fatal("valid record was rejected")
	}
	if raw.id != 4242 || raw.pid != 777 {
		t.Fatalf("id/pid = %d/%d, want 4242/777", raw.id, raw.pid)
	}
	if raw.owner != "TestApp" || raw.name != "A Window" {
		t.Fatalf("owner/name = %q/%q", raw.owner, raw.name)
	}
	if raw.x != 10 || raw.y != 20 || raw.w != 800 || raw.h != 600 {
		t.Fatalf("bounds = %v,%v %vx%v", raw.x, raw.y, raw.w, raw.h)
	}
	if !raw.onScreen {
		t.Fatal("onScreen = false, want true")
	}
}

func TestParseWindowRecordRequiresIDAndPID(t *testing.T) {
	for _, missing := range []string{keyWindowNumber, keyWindowOwnerPID} {
		values := sampleWindow()
		delete(values, missing)
		if _, ok := parseWindowRecord(values); ok {
			t.Fatalf("record without %s was accepted", missing)
		}
	}
}

func TestWindowFilter(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(mapWindowValues)
		keep   bool
	}{
		{"normal", func(mapWindowValues) {}, true},
		{"zero width", func(m mapWindowValues) { m[keyWindowBounds].(mapWindowValues)["Width"] = float64(0) }, false},
		{"zero height", func(m mapWindowValues) { m[keyWindowBounds].(mapWindowValues)["Height"] = float64(0) }, false},
		{"non-zero layer", func(m mapWindowValues) { m[keyWindowLayer] = float64(101) }, false},
		{"zero pid", func(m mapWindowValues) { m[keyWindowOwnerPID] = float64(0) }, false},
		{"zero id", func(m mapWindowValues) { m[keyWindowNumber] = float64(0) }, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			values := sampleWindow()
			test.mutate(values)
			raw, ok := parseWindowRecord(values)
			if !ok {
				t.Fatal("parse failed")
			}
			_, keep := raw.window()
			if keep != test.keep {
				t.Fatalf("keep = %v, want %v", keep, test.keep)
			}
		})
	}
}

func TestWindowFilterKeepsOffscreenLayerZero(t *testing.T) {
	values := sampleWindow()
	values[keyWindowOnscreen] = false
	raw, _ := parseWindowRecord(values)
	window, keep := raw.window()
	if !keep {
		t.Fatal("off-screen layer-0 window should be listed")
	}
	if window.OnScreen {
		t.Fatal("OnScreen = true, want false")
	}
}

func TestUsableAllowsOtherLayers(t *testing.T) {
	values := sampleWindow()
	values[keyWindowLayer] = float64(8)
	raw, _ := parseWindowRecord(values)
	if !raw.usable() {
		t.Fatal("lookup records should not require layer 0")
	}
	if _, keep := raw.window(); keep {
		t.Fatal("List must still skip non-zero layers")
	}
}

func TestBoundsMissing(t *testing.T) {
	values := sampleWindow()
	delete(values, keyWindowBounds)
	raw, ok := parseWindowRecord(values)
	if !ok {
		t.Fatal("parse failed")
	}
	if raw.w != 0 || raw.h != 0 {
		t.Fatalf("bounds = %vx%v, want 0x0", raw.w, raw.h)
	}
	if _, keep := raw.window(); keep {
		t.Fatal("window without bounds should be skipped")
	}
}
