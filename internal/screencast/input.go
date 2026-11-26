package screencast

import (
	"errors"
	"math"
	"unicode/utf8"
)

// Input is an action against the current screen, with pointer coordinates
// normalized to the displayed source.
type Input struct {
	Action string  `json:"action"`
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	DX     float64 `json:"dx,omitempty"`
	DY     float64 `json:"dy,omitempty"`
	Text   string  `json:"text,omitempty"`
	Key    string  `json:"key,omitempty"`
}

type Controller interface {
	Send(Input) error
	Close()
}

func (input Input) validate() error {
	switch input.Action {
	case "move", "down", "drag", "up", "click", "right", "scroll":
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
		if _, ok := screenKeys[input.Key]; !ok {
			return errors.New("unknown screen cast key")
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

var screenKeys = map[string]keyEvent{
	"enter": {36, 0}, "backspace": {51, 0}, "esc": {53, 0}, "tab": {48, 0},
	"left": {123, 0}, "right": {124, 0}, "down": {125, 0}, "up": {126, 0},
	"cmd+a": {0, command}, "cmd+c": {8, command}, "cmd+v": {9, command}, "cmd+z": {6, command},
}
