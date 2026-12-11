package core

import "testing"

func TestIsHexID(t *testing.T) {
	cases := []struct {
		id   string
		n    int
		want bool
	}{
		{"0a1b2c3d", 8, true},
		{"0a1b2c3D", 8, false},
		{"0a1b2c3", 8, false},
		{"0a1b2c3d4", 8, false},
		{"0123456789abcdef", 16, true},
		{"", 0, true},
	}
	for _, c := range cases {
		if got := IsHexID(c.id, c.n); got != c.want {
			t.Fatalf("IsHexID(%q, %d) = %v", c.id, c.n, got)
		}
	}
}

func TestNewHexID(t *testing.T) {
	for _, n := range []int{4, 8} {
		id := NewHexID(n)
		if len(id) != 2*n {
			t.Fatalf("NewHexID(%d) = %q", n, id)
		}
		if !IsHexID(id, 2*n) {
			t.Fatalf("NewHexID(%d) = %q", n, id)
		}
	}
}
