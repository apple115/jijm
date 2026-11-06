//go:build darwin

package native

import (
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf16"
)

// CoreGraphics event types used by the backend.
const (
	eventLeftMouseDown  = 1
	eventLeftMouseUp    = 2
	eventRightMouseDown = 3
	eventRightMouseUp   = 4
	eventMouseMoved     = 5
	eventScrollWheel    = 22
	eventOtherMouseDown = 25
	eventOtherMouseUp   = 26
)

// CGEventField values. Fields 51, 91 and 92 are private window-association
// fields used by Chromium for background input.
const (
	fieldMouseEventClickState = 1
	fieldMouseEventButton     = 3
	fieldMouseEventSubtype    = 7
	fieldWindowNumber         = 51
	fieldWindowUnderPointer   = 91
	fieldWindowCanHandleEvent = 92
	mouseEventSubtypeWindow   = 3
)

// CGEventFlags.
const (
	flagAlphaShift  = 1 << 16
	flagShift       = 1 << 17
	flagControl     = 1 << 18
	flagAlternate   = 1 << 19
	flagCommand     = 1 << 20
	flagSecondaryFn = 1 << 23
)

// CGScrollEventUnitPixel.
const scrollEventUnitPixel = 0

type mouseBinding struct {
	down, up uint32
	button   uint32
	primer   bool
}

func mouseBindingFor(button string) (mouseBinding, error) {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "", "left":
		return mouseBinding{down: eventLeftMouseDown, up: eventLeftMouseUp, button: 0, primer: true}, nil
	case "right":
		return mouseBinding{down: eventRightMouseDown, up: eventRightMouseUp, button: 1, primer: true}, nil
	case "middle", "center":
		return mouseBinding{down: eventOtherMouseDown, up: eventOtherMouseUp, button: 2}, nil
	default:
		return mouseBinding{}, fmt.Errorf("unknown mouse button %q", button)
	}
}

// modifierMask maps caller-facing modifier names to CGEventFlags.
func modifierMask(mods []string) uint64 {
	var mask uint64
	for _, mod := range mods {
		switch strings.ToLower(strings.TrimSpace(mod)) {
		case "cmd", "command", "meta", "super":
			mask |= flagCommand
		case "shift":
			mask |= flagShift
		case "ctrl", "control":
			mask |= flagControl
		case "alt", "option", "opt":
			mask |= flagAlternate
		case "fn", "function":
			mask |= flagSecondaryFn
		case "caps", "capslock", "caps_lock":
			mask |= flagAlphaShift
		}
	}
	return mask
}

type keyStroke struct {
	code   uint16
	shift  bool
	mapped bool
}

// keyStrokes is the US-layout keycode map used to give synthetic events a
// plausible virtual key in addition to their Unicode payload.
var keyStrokes = map[rune]keyStroke{
	'a': {code: 0}, 's': {code: 1}, 'd': {code: 2}, 'f': {code: 3},
	'h': {code: 4}, 'g': {code: 5}, 'z': {code: 6}, 'x': {code: 7},
	'c': {code: 8}, 'v': {code: 9}, 'b': {code: 11}, 'q': {code: 12},
	'w': {code: 13}, 'e': {code: 14}, 'r': {code: 15}, 'y': {code: 16},
	't': {code: 17}, '1': {code: 18}, '2': {code: 19}, '3': {code: 20},
	'4': {code: 21}, '6': {code: 22}, '5': {code: 23}, '=': {code: 24},
	'9': {code: 25}, '7': {code: 26}, '-': {code: 27}, '8': {code: 28},
	'0': {code: 29}, ']': {code: 30}, 'o': {code: 31}, 'u': {code: 32},
	'[': {code: 33}, 'i': {code: 34}, 'p': {code: 35}, 'l': {code: 37},
	'j': {code: 38}, '\'': {code: 39}, 'k': {code: 40}, ';': {code: 41},
	'\\': {code: 42}, ',': {code: 43}, '/': {code: 44}, 'n': {code: 45},
	'm': {code: 46}, '.': {code: 47}, ' ': {code: 49}, '\n': {code: 36},
	'\r': {code: 36}, '\t': {code: 48}, '_': {code: 27, shift: true},
	':': {code: 41, shift: true}, '"': {code: 39, shift: true},
	'?': {code: 44, shift: true}, '!': {code: 18, shift: true},
	'@': {code: 19, shift: true}, '#': {code: 20, shift: true},
	'$': {code: 21, shift: true}, '%': {code: 23, shift: true},
	'^': {code: 22, shift: true}, '&': {code: 28, shift: true},
	'*': {code: 25, shift: true}, '(': {code: 29, shift: true},
	')': {code: 29, shift: true}, '+': {code: 24, shift: true},
	'{': {code: 33, shift: true}, '}': {code: 30, shift: true},
	'|': {code: 42, shift: true}, '<': {code: 43, shift: true},
	'>': {code: 47, shift: true},
}

// keyStrokeFor picks a virtual key. Unmapped runes still receive a Unicode
// payload, so they are delivered as text even though the keycode is 0.
func keyStrokeFor(r rune) keyStroke {
	if stroke, ok := keyStrokes[r]; ok {
		stroke.mapped = true
		return stroke
	}
	lower := unicode.ToLower(r)
	if lower != r {
		if stroke, ok := keyStrokes[lower]; ok {
			stroke.shift = true
			stroke.mapped = true
			return stroke
		}
	}
	return keyStroke{code: 0}
}

func utf16Payload(text string) []uint16 {
	return utf16.Encode([]rune(text))
}

func clamp01(v float64) float64 {
	switch {
	case math.IsNaN(v) || v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}

// windowPoint converts normalized window coordinates into a global screen
// point and the window-local point used by CGEventSetWindowLocation.
func windowPoint(w Window, x, y float64) (globalX, globalY, localX, localY float64) {
	x = clamp01(x)
	y = clamp01(y)
	localX = x * w.W
	localY = y * w.H
	return w.X + localX, w.Y + localY, localX, localY
}

func clampInt32(v float64) int32 {
	switch {
	case math.IsNaN(v):
		return 0
	case v > math.MaxInt32:
		return math.MaxInt32
	case v < math.MinInt32:
		return math.MinInt32
	default:
		return int32(math.Round(v))
	}
}

func scrollDeltas(dx, dy float64) (int32, int32) {
	return clampInt32(dx), clampInt32(dy)
}
