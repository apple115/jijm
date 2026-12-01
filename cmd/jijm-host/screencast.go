package main

import (
	"context"

	"jijm/internal/remote"
	"jijm/internal/screencast"
)

var _ remote.ScreenCastBackend = (*hostRuntime)(nil)

// ScreenCastAvailable reports whether this host process can capture the local
// desktop session (platform support plus OS permissions).
func (r *hostRuntime) ScreenCastAvailable() bool {
	return screencast.Available()
}

// CaptureScreen captures and encodes the desktop or selected window via the
// platform screencast backend.
func (r *hostRuntime) CaptureScreen(ctx context.Context, config screencast.Config, deliver func(context.Context, screencast.Frame) error) error {
	return screencast.Capture(ctx, config, deliver)
}

// ScreenCastWindows lists capturable windows on this host.
func (r *hostRuntime) ScreenCastWindows(ctx context.Context) ([]screencast.Window, error) {
	return screencast.Windows(ctx)
}

// CanControlScreen reports whether this host process has OS permission to
// inject pointer and keyboard events.
func (r *hostRuntime) CanControlScreen() bool {
	return screencast.CanControl()
}

// NewScreenController returns an OS-specific input controller for the active
// screen cast session.
func (r *hostRuntime) NewScreenController(windowID uint32) screencast.Controller {
	return screencast.NewController(windowID)
}
