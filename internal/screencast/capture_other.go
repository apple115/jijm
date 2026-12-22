//go:build !darwin || ios

package screencast

import "context"

// Available reports whether the current process can capture a display.
func Available() bool { return false }

func capture(context.Context, Config, func(context.Context, Frame) error) error {
	return errUnsupported
}

func Windows(context.Context) ([]Window, error) { return nil, errUnsupported }

func RequestRecording() bool { return false }
