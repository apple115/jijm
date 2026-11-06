//go:build darwin

package native

import (
	"testing"
)

func TestMouseBindingFor(t *testing.T) {
	tests := []struct {
		button string
		down   uint32
		up     uint32
		number uint32
		primer bool
	}{
		{"", eventLeftMouseDown, eventLeftMouseUp, 0, true},
		{"left", eventLeftMouseDown, eventLeftMouseUp, 0, true},
		{"LEFT", eventLeftMouseDown, eventLeftMouseUp, 0, true},
		{"right", eventRightMouseDown, eventRightMouseUp, 1, true},
		{"middle", eventOtherMouseDown, eventOtherMouseUp, 2, false},
		{"center", eventOtherMouseDown, eventOtherMouseUp, 2, false},
	}
	for _, test := range tests {
		binding, err := mouseBindingFor(test.button)
		if err != nil {
			t.Fatalf("%q: %v", test.button, err)
		}
		if binding.down != test.down || binding.up != test.up || binding.button != test.number || binding.primer != test.primer {
			t.Fatalf("%q: got %+v", test.button, binding)
		}
	}
	if _, err := mouseBindingFor("thumb"); err == nil {
		t.Fatal("unknown button accepted")
	}
}

func TestModifierMask(t *testing.T) {
	tests := []struct {
		mods []string
		want uint64
	}{
		{nil, 0},
		{[]string{"cmd"}, flagCommand},
		{[]string{"Command"}, flagCommand},
		{[]string{"shift", "alt"}, flagShift | flagAlternate},
		{[]string{"ctrl", "option", "fn"}, flagControl | flagAlternate | flagSecondaryFn},
		{[]string{"capslock"}, flagAlphaShift},
		{[]string{"nonsense"}, 0},
	}
	for _, test := range tests {
		if got := modifierMask(test.mods); got != test.want {
			t.Fatalf("%v: got %#x, want %#x", test.mods, got, test.want)
		}
	}
}

func TestKeyStrokeFor(t *testing.T) {
	tests := []struct {
		r      rune
		code   uint16
		shift  bool
		mapped bool
	}{
		{'a', 0, false, true},
		{'A', 0, true, true},
		{'!', 18, true, true},
		{'1', 18, false, true},
		{' ', 49, false, true},
		{'\n', 36, false, true},
		{'\t', 48, false, true},
		{'中', 0, false, false},
	}
	for _, test := range tests {
		stroke := keyStrokeFor(test.r)
		if stroke.code != test.code || stroke.shift != test.shift || stroke.mapped != test.mapped {
			t.Fatalf("%q: got %+v, want code=%d shift=%v mapped=%v", test.r, stroke, test.code, test.shift, test.mapped)
		}
	}
}

func TestUTF16Payload(t *testing.T) {
	if got := utf16Payload("ab"); len(got) != 2 || got[0] != 'a' || got[1] != 'b' {
		t.Fatalf("ascii payload = %v", got)
	}
	if got := utf16Payload("😀"); len(got) != 2 {
		t.Fatalf("astral payload has %d units, want 2", len(got))
	}
}

func TestWindowPoint(t *testing.T) {
	window := Window{X: 100, Y: 50, W: 200, H: 100}
	gx, gy, lx, ly := windowPoint(window, 0.5, 0.25)
	if gx != 200 || gy != 75 || lx != 100 || ly != 25 {
		t.Fatalf("got global %v,%v local %v,%v", gx, gy, lx, ly)
	}
	gx, gy, lx, ly = windowPoint(window, -1, 2)
	if gx != 100 || gy != 150 || lx != 0 || ly != 100 {
		t.Fatalf("clamp got global %v,%v local %v,%v", gx, gy, lx, ly)
	}
}

func TestScrollDeltas(t *testing.T) {
	if dx, dy := scrollDeltas(12.4, -7.6); dx != 12 || dy != -8 {
		t.Fatalf("got %d,%d", dx, dy)
	}
	if dx, dy := scrollDeltas(1e12, -1e12); dx != 2147483647 || dy != -2147483648 {
		t.Fatalf("clamp got %d,%d", dx, dy)
	}
}

func TestFocusRecordBytes(t *testing.T) {
	record := focusRecord(0x12345678, true)
	if len(record) != 248 {
		t.Fatalf("record length = %d", len(record))
	}
	if record[0x04] != 0xF8 || record[0x08] != 0x0D || record[0x8A] != 0x01 {
		t.Fatalf("header = %#x %#x %#x", record[0x04], record[0x08], record[0x8A])
	}
	if got := record[0x3C:0x40]; got[0] != 0x78 || got[1] != 0x56 || got[2] != 0x34 || got[3] != 0x12 {
		t.Fatalf("window bytes = % x", got)
	}
	defocus := focusRecord(0x12345678, false)
	if defocus[0x8A] != 0x02 {
		t.Fatalf("defocus state = %#x", defocus[0x8A])
	}
}

func TestMakeKeyRecordBytes(t *testing.T) {
	for _, kind := range []byte{0x01, 0x02} {
		record := makeKeyRecord(0xAABBCCDD, kind)
		if len(record) != 248 {
			t.Fatalf("record length = %d", len(record))
		}
		if record[0x04] != 0xF8 || record[0x08] != kind || record[0x3A] != 0x10 {
			t.Fatalf("header = %#x %#x %#x", record[0x04], record[0x08], record[0x3A])
		}
		for i := 0x20; i < 0x30; i++ {
			if record[i] != 0xFF {
				t.Fatalf("byte %#x = %#x, want 0xff", i, record[i])
			}
		}
		if got := record[0x3C:0x40]; got[0] != 0xDD || got[1] != 0xCC || got[2] != 0xBB || got[3] != 0xAA {
			t.Fatalf("window bytes = % x", got)
		}
	}
}

func TestClamp01(t *testing.T) {
	tests := map[float64]float64{-1: 0, 0: 0, 0.5: 0.5, 1: 1, 2: 1}
	for input, want := range tests {
		if got := clamp01(input); got != want {
			t.Fatalf("clamp01(%v) = %v, want %v", input, got, want)
		}
	}
}
