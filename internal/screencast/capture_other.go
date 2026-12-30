//go:build (!darwin || ios) && !windows

package screencast

import "context"

func Available() bool { return false }

func capture(context.Context, Config, func(context.Context, Frame) error) error {
	return errUnsupported
}

func Windows(context.Context) ([]Window, error) { return nil, errUnsupported }

func RequestRecording() bool { return false }
