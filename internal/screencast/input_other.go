//go:build (!darwin || ios) && !windows

package screencast

import (
	"context"
	"errors"
)

func CanControl() bool                { return false }
func NewController(uint32) Controller { return nil }

func RequestControl() bool { return false }

func FrontmostWindow() (Window, error) {
	return Window{}, errors.New("window list is unavailable")
}

func Applications(context.Context) ([]App, error) {
	return nil, errors.New("application list is unavailable")
}
