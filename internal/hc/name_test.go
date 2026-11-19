package hc

import (
	"strings"
	"testing"
)

// TestValidName pins the rules hc enforces on terminal.run names: length,
// character set, the first character, and the address shape it refuses.
func TestValidName(t *testing.T) {
	cases := []struct {
		name  string
		valid bool
	}{
		// Accepted by hc.
		{"a", true},
		{"9", true},
		{"terminal-1", true},
		{"terminal_32", true},
		{"build-box_2", true},
		{"terminal-probe", true},
		{"t0", true},
		{"ta", true},
		{"t1a", true},
		{strings.Repeat("a", MaxNameLen), true},

		// Length.
		{"", false},
		{strings.Repeat("a", MaxNameLen+1), false},

		// Character set and first character.
		{"Terminal", false},
		{"terminal 1", false},
		{"终端 1", false},
		{"terminal.1", false},
		{"-terminal", false},
		{"_terminal", false},

		// Address shapes: hc refuses these as names.
		{"t7", false},
		{"t1", false},
		{"t10", false},
		{"t13k", false},
		{"t1g2", false},
	}
	for _, tc := range cases {
		if got := ValidName(tc.name); got != tc.valid {
			t.Errorf("ValidName(%q) = %v, want %v", tc.name, got, tc.valid)
		}
	}
}
