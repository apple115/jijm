//go:build darwin

package native

import "testing"

func TestBgraToRGBA(t *testing.T) {
	// 2x2 BGRA with four bytes of row padding.
	src := []byte{
		1, 2, 3, 4, 5, 6, 7, 8, 0xEE, 0xEE, 0xEE, 0xEE,
		9, 10, 11, 12, 13, 14, 15, 16, 0xEE, 0xEE, 0xEE, 0xEE,
	}
	want := []byte{
		3, 2, 1, 4, 7, 6, 5, 8,
		11, 10, 9, 12, 15, 14, 13, 16,
	}
	got, ok := bgraToRGBA(src, 2, 2, 12)
	if !ok {
		t.Fatal("conversion failed")
	}
	if len(got) != 16 {
		t.Fatalf("length = %d, want 16", len(got))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("byte %d = %d, want %d (got % x)", i, got[i], want[i], got)
		}
	}
}

func TestBgraToRGBARejectsBadGeometry(t *testing.T) {
	valid := make([]byte, 16)
	tests := []struct {
		name                  string
		width, height, stride int
		src                   []byte
	}{
		{"zero width", 0, 2, 8, valid},
		{"zero height", 2, 0, 8, valid},
		{"short stride", 2, 2, 4, valid},
		{"short buffer", 2, 2, 8, valid[:15]},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, ok := bgraToRGBA(test.src, test.width, test.height, test.stride); ok {
				t.Fatal("invalid geometry was accepted")
			}
		})
	}
}
