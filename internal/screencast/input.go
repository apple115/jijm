package screencast

import (
	"errors"
	"math"
	"unicode/utf8"
)

// Input is an action against the current screen, with pointer coordinates
// normalized to the displayed source.
type Input struct {
	Action    string    `json:"action"`
	X         float64   `json:"x,omitempty"`
	Y         float64   `json:"y,omitempty"`
	DX        float64   `json:"dx,omitempty"`
	DY        float64   `json:"dy,omitempty"`
	Text      string    `json:"text,omitempty"`
	Key       string    `json:"key,omitempty"`
	Modifiers uint8     `json:"modifiers,omitempty"`
	Viewport  *Viewport `json:"viewport,omitempty"`
	WindowID  uint32    `json:"window_id,omitempty"`
	BundleID  string    `json:"bundle_id,omitempty"`

	// Delivery statistics for the "cast_stats" action, reported by the
	// viewer over a measurement window so the host can adapt the encoding
	// bitrate. They are not pointer/keyboard input and never reach a
	// Controller.
	ReceivedFrames   int `json:"received_frames,omitempty"`
	SeqGaps          int `json:"seq_gaps,omitempty"`
	Freezes          int `json:"freezes,omitempty"`
	KeyframeRequests int `json:"keyframe_requests,omitempty"`
	WindowMS         int `json:"window_ms,omitempty"`
}

type Controller interface {
	Send(Input) error
	Close()
}

func (input Input) validate() error {
	switch input.Action {
	case "move", "down", "drag", "up", "click", "click2", "double", "right", "scroll":
		if math.IsNaN(input.X) || math.IsNaN(input.Y) ||
			input.X < 0 || input.X > 1 || input.Y < 0 || input.Y > 1 ||
			math.IsNaN(input.DX) || math.IsNaN(input.DY) || math.Abs(input.DX) > 500 || math.Abs(input.DY) > 500 {
			return errors.New("invalid screen cast pointer coordinates")
		}
	case "text":
		if len(input.Text) == 0 || len(input.Text) > 4096 || !utf8.ValidString(input.Text) {
			return errors.New("invalid screen cast text")
		}
	case "key":
		_, err := input.resolvedKey()
		return err
	case "show_window":
		if input.WindowID == 0 {
			return errors.New("invalid screen cast window")
		}
	case "open_app":
		if len(input.BundleID) == 0 || len(input.BundleID) > 256 {
			return errors.New("invalid screen cast application")
		}
	default:
		return errors.New("unknown screen cast input")
	}
	return nil
}

type keyEvent struct {
	code  uint16
	flags uint64
}

const command = 1 << 20

func (input Input) resolvedKey() (keyEvent, error) {
	key, ok := screenKeys[input.Key]
	if !ok || input.Modifiers > 15 {
		return keyEvent{}, errors.New("invalid screen cast key or modifiers")
	}
	for bit, mask := range []uint64{1 << 18, 1 << 17, 1 << 19, command} {
		if input.Modifiers&(1<<bit) != 0 {
			key.flags |= mask
		}
	}
	return key, nil
}

var screenKeys = map[string]keyEvent{
	"enter": {36, 0}, "backspace": {51, 0}, "esc": {53, 0}, "tab": {48, 0},
	"left": {123, 0}, "right": {124, 0}, "down": {125, 0}, "up": {126, 0},
	"cmd+a": {0, command}, "cmd+c": {8, command}, "cmd+v": {9, command}, "cmd+z": {6, command},
	"a": {0, 0}, "s": {1, 0}, "d": {2, 0}, "f": {3, 0}, "h": {4, 0}, "g": {5, 0},
	"z": {6, 0}, "x": {7, 0}, "c": {8, 0}, "v": {9, 0}, "b": {11, 0}, "q": {12, 0},
	"w": {13, 0}, "e": {14, 0}, "r": {15, 0}, "y": {16, 0}, "t": {17, 0},
	"1": {18, 0}, "2": {19, 0}, "3": {20, 0}, "4": {21, 0}, "6": {22, 0}, "5": {23, 0},
	"=": {24, 0}, "9": {25, 0}, "7": {26, 0}, "-": {27, 0}, "8": {28, 0}, "0": {29, 0},
	"]": {30, 0}, "o": {31, 0}, "u": {32, 0}, "[": {33, 0}, "i": {34, 0}, "p": {35, 0},
	"l": {37, 0}, "j": {38, 0}, "'": {39, 0}, "k": {40, 0}, ";": {41, 0}, "\\": {42, 0},
	",": {43, 0}, "/": {44, 0}, "n": {45, 0}, "m": {46, 0}, ".": {47, 0}, " ": {49, 0}, "`": {50, 0},
}
