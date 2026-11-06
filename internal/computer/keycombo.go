package computer

import (
	"fmt"
	"strings"
	"unicode"
)

// namedKeys maps the names accepted by ParseKeyCombo to ANSI virtual key
// codes. Arrow aliases make both "down" and "downarrow" work.
var namedKeys = map[string]int{
	"enter": 36, "return": 36,
	"tab":       48,
	"esc":       53,
	"escape":    53,
	"space":     49,
	"spacebar":  49,
	"backspace": 51,
	"delete":    117, "forwarddelete": 117,
	"home":   115,
	"end":    119,
	"pageup": 116, "pgup": 116,
	"pagedown": 121, "pgdn": 121,
	"up": 126, "uparrow": 126,
	"down": 125, "downarrow": 125,
	"left": 123, "leftarrow": 123,
	"right": 124, "rightarrow": 124,
}

// ansiKeys is the US-layout ANSI virtual key map. Shift reports whether the
// character sits on the shifted plane of its key.
type ansiKey struct {
	code  int
	shift bool
}

var ansiKeys = map[rune]ansiKey{
	'a': {0, false}, 's': {1, false}, 'd': {2, false}, 'f': {3, false},
	'h': {4, false}, 'g': {5, false}, 'z': {6, false}, 'x': {7, false},
	'c': {8, false}, 'v': {9, false}, 'b': {11, false}, 'q': {12, false},
	'w': {13, false}, 'e': {14, false}, 'r': {15, false}, 'y': {16, false},
	't': {17, false}, '1': {18, false}, '2': {19, false}, '3': {20, false},
	'4': {21, false}, '6': {22, false}, '5': {23, false}, '=': {24, false},
	'9': {25, false}, '7': {26, false}, '-': {27, false}, '8': {28, false},
	'0': {29, false}, ']': {30, false}, 'o': {31, false}, 'u': {32, false},
	'[': {33, false}, 'i': {34, false}, 'p': {35, false}, 'l': {37, false},
	'j': {38, false}, '\'': {39, false}, 'k': {40, false}, ';': {41, false},
	'\\': {42, false}, ',': {43, false}, '/': {44, false}, 'n': {45, false},
	'm': {46, false}, '.': {47, false}, '`': {50, false},
	'_': {27, true}, ':': {41, true}, '"': {39, true}, '?': {44, true},
	'!': {18, true}, '@': {19, true}, '#': {20, true}, '$': {21, true},
	'%': {23, true}, '^': {22, true}, '&': {28, true}, '*': {25, true},
	'(': {29, true}, ')': {29, true}, '+': {24, true}, '{': {33, true},
	'}': {30, true}, '|': {42, true}, '<': {43, true}, '>': {47, true},
	'~': {50, true},
}

// shiftedRunes maps the unshifted character of a key to the character its
// shifted plane produces, so "shift+1" types "!".
var shiftedRunes = map[rune]rune{
	'`': '~', '1': '!', '2': '@', '3': '#', '4': '$', '5': '%',
	'6': '^', '7': '&', '8': '*', '9': '(', '0': ')', '-': '_',
	'=': '+', '[': '{', ']': '}', '\\': '|', ';': ':', '\'': '"',
	',': '<', '.': '>', '/': '?',
}

var modifierAliases = map[string]string{
	"cmd": "command", "command": "command", "meta": "command", "super": "command",
	"ctrl": "control", "control": "control",
	"alt": "option", "option": "option", "opt": "option",
	"shift": "shift",
}

// ParseKeyCombo parses one key combination such as "enter", "cmd+c" or
// "ctrl+shift+t" into the virtual key code, macOS modifier names and the
// Unicode payload Keys should carry.
//
// text is empty for named keys and for combinations with command, control or
// option, which are shortcuts the frontmost app interprets from the key code.
// A plain character carries itself as text, and a shifted one carries its
// shifted character, because synthesized cross-process keys only type when
// they include an explicit Unicode payload.
func ParseKeyCombo(s string) (keyCode int, mods []string, text string, err error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return 0, nil, "", fmt.Errorf("key combination is empty")
	}
	modifiers := map[string]bool{}
	keyPart := ""
	for _, part := range strings.Split(raw, "+") {
		token := strings.TrimSpace(part)
		if token == "" {
			return 0, nil, "", fmt.Errorf("key combination %q has an empty part", raw)
		}
		if mod, ok := modifierAliases[strings.ToLower(token)]; ok {
			modifiers[mod] = true
			continue
		}
		if keyPart != "" {
			return 0, nil, "", fmt.Errorf("key combination %q has more than one key", raw)
		}
		keyPart = token
	}
	if keyPart == "" {
		return 0, nil, "", fmt.Errorf("key combination %q has no key", raw)
	}

	lower := strings.ToLower(keyPart)
	if code, ok := namedKeys[lower]; ok {
		payload := ""
		if (lower == "space" || lower == "spacebar") && !shortcutModifier(modifiers) {
			payload = " "
		}
		return code, orderedModifiers(modifiers), payload, nil
	}

	runes := []rune(keyPart)
	if len(runes) != 1 {
		return 0, nil, "", fmt.Errorf("unknown key %q; use a letter, digit, enter, esc, tab, space, backspace, delete, home, end, pageup, pagedown, or an arrow", keyPart)
	}
	typed := runes[0]
	key, ok := ansiKeys[unicode.ToLower(typed)]
	if !ok {
		return 0, nil, "", fmt.Errorf("unknown key %q; use a letter, digit, enter, esc, tab, space, backspace, delete, home, end, pageup, pagedown, or an arrow", keyPart)
	}
	shifted := key.shift || unicode.IsUpper(typed) || modifiers["shift"]
	if shifted {
		modifiers["shift"] = true
	}
	if shortcutModifier(modifiers) {
		return key.code, orderedModifiers(modifiers), "", nil
	}
	if key.shift {
		// "!" and friends already name their shifted character.
		return key.code, orderedModifiers(modifiers), string(typed), nil
	}
	if unicode.IsLetter(typed) {
		if shifted {
			return key.code, orderedModifiers(modifiers), string(unicode.ToUpper(typed)), nil
		}
		return key.code, orderedModifiers(modifiers), string(unicode.ToLower(typed)), nil
	}
	if shifted {
		if out, ok := shiftedRunes[typed]; ok {
			return key.code, orderedModifiers(modifiers), string(out), nil
		}
	}
	return key.code, orderedModifiers(modifiers), string(typed), nil
}

func shortcutModifier(modifiers map[string]bool) bool {
	return modifiers["command"] || modifiers["control"] || modifiers["option"]
}

func orderedModifiers(modifiers map[string]bool) []string {
	var mods []string
	for _, name := range []string{"control", "option", "shift", "command"} {
		if modifiers[name] {
			mods = append(mods, name)
		}
	}
	return mods
}
