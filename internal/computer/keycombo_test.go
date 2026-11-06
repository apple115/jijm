package computer

import (
	"strings"
	"testing"
)

func TestParseKeyComboNamedKeys(t *testing.T) {
	tests := []struct {
		combo string
		code  int
		text  string
	}{
		{"enter", 36, ""},
		{"return", 36, ""},
		{"esc", 53, ""},
		{"escape", 53, ""},
		{"tab", 48, ""},
		{"space", 49, " "},
		{"backspace", 51, ""},
		{"delete", 117, ""},
		{"home", 115, ""},
		{"end", 119, ""},
		{"pageup", 116, ""},
		{"pgdn", 121, ""},
		{"up", 126, ""},
		{"downarrow", 125, ""},
		{"left", 123, ""},
		{"rightarrow", 124, ""},
	}
	for _, tc := range tests {
		code, mods, text, err := ParseKeyCombo(tc.combo)
		if err != nil {
			t.Fatalf("%q: %v", tc.combo, err)
		}
		if code != tc.code || text != tc.text || len(mods) != 0 {
			t.Fatalf("%q = %d, %v, %q; want %d, no mods, %q", tc.combo, code, mods, text, tc.code, tc.text)
		}
	}
}

func TestParseKeyComboShortcuts(t *testing.T) {
	tests := []struct {
		combo string
		code  int
		mods  []string
	}{
		{"cmd+c", 8, []string{"command"}},
		{"command+c", 8, []string{"command"}},
		{"ctrl+shift+t", 17, []string{"control", "shift"}},
		{"alt+x", 7, []string{"option"}},
		{"opt+left", 123, []string{"option"}},
		{"cmd+shift+z", 6, []string{"shift", "command"}},
		{"ctrl+alt+shift+cmd+a", 0, []string{"control", "option", "shift", "command"}},
		{"cmd+space", 49, []string{"command"}},
	}
	for _, tc := range tests {
		code, mods, text, err := ParseKeyCombo(tc.combo)
		if err != nil {
			t.Fatalf("%q: %v", tc.combo, err)
		}
		if code != tc.code || strings.Join(mods, ",") != strings.Join(tc.mods, ",") || text != "" {
			t.Fatalf("%q = %d, %v, %q; want %d, %v, no text", tc.combo, code, mods, text, tc.code, tc.mods)
		}
	}
}

func TestParseKeyComboCharacters(t *testing.T) {
	tests := []struct {
		combo string
		code  int
		mods  []string
		text  string
	}{
		{"a", 0, nil, "a"},
		{"A", 0, []string{"shift"}, "A"},
		{"shift+a", 0, []string{"shift"}, "A"},
		{"1", 18, nil, "1"},
		{"shift+1", 18, []string{"shift"}, "!"},
		{"!", 18, []string{"shift"}, "!"},
		{"?", 44, []string{"shift"}, "?"},
		{"/", 44, nil, "/"},
		{"shift+/", 44, []string{"shift"}, "?"},
	}
	for _, tc := range tests {
		code, mods, text, err := ParseKeyCombo(tc.combo)
		if err != nil {
			t.Fatalf("%q: %v", tc.combo, err)
		}
		if code != tc.code || strings.Join(mods, ",") != strings.Join(tc.mods, ",") || text != tc.text {
			t.Fatalf("%q = %d, %v, %q; want %d, %v, %q", tc.combo, code, mods, text, tc.code, tc.mods, tc.text)
		}
	}
}

func TestParseKeyComboRejectsBadCombinations(t *testing.T) {
	for _, combo := range []string{"", "   ", "cmd", "cmd+", "+a", "a+b", "media", "cmd+hyper"} {
		if _, _, _, err := ParseKeyCombo(combo); err == nil {
			t.Fatalf("%q: no error", combo)
		}
	}
}
