// Package screencast captures and encodes the active Mac GUI session on demand.
package screencast

import (
	"context"
	"errors"
)

// Config selects a capture source and an encoding budget. A zero WindowID
// selects the main display.
type Config struct {
	WindowID uint32
	FPS      int
	MaxWidth int
	Bitrate  int
}

// Frame is an H.264 AVCC access unit. Keyframes include SPS and PPS.
type Frame struct {
	Data          []byte
	Width, Height int
	Keyframe      bool
}

// Window is an on-screen window offered by the Mac GUI as a capture source.
type Window struct {
	ID    uint32 `json:"id"`
	Title string `json:"title"`
	Owner string `json:"owner"`
}

var errUnsupported = errors.New("screen casting is unavailable on this platform")

// Capture streams the chosen source until ctx is canceled or a capture,
// encoding, or delivery error occurs. A delivery callback must honor ctx.
func Capture(ctx context.Context, config Config, deliver func(context.Context, Frame) error) error {
	if deliver == nil {
		return errors.New("screen cast delivery callback is required")
	}
	if config.FPS == 0 {
		config.FPS = 30
	}
	if config.MaxWidth == 0 {
		config.MaxWidth = 1920
	}
	if config.Bitrate == 0 {
		config.Bitrate = 4_000_000
	}
	if config.FPS < 1 || config.FPS > 60 || config.MaxWidth < 16 || config.MaxWidth > 3840 || config.Bitrate < 1 {
		return errors.New("invalid screen cast encoding configuration")
	}
	return capture(ctx, config, deliver)
}
