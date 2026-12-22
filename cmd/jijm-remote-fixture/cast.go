//go:build darwin && !ios

package main

import (
	"context"

	"jijm/internal/remote"
	"jijm/internal/screencast"
)

// castFixtureBackend wraps the fixture backend with the real macOS screen
// capture backend so the simulator smoke flow can exercise live casting
// (capture, pacing, HEVC, viewer statistics) against the fixture's canned
// chats. It is only wired in with -cast; without the flag the fixture
// advertises no screen-cast capability, exactly as before.
type castFixtureBackend struct {
	*fixtureBackend
}

func (b *castFixtureBackend) ScreenCastAvailable() bool { return screencast.Available() }

func (b *castFixtureBackend) RequestScreenCastPermission() { screencast.RequestRecording() }

func (b *castFixtureBackend) CanControlScreen() bool { return screencast.CanControl() }

func (b *castFixtureBackend) RequestScreenControlPermission() {}

func (b *castFixtureBackend) CaptureScreen(ctx context.Context, config screencast.Config,
	deliver func(context.Context, screencast.Frame) error) error {
	return screencast.Capture(ctx, config, deliver)
}

func (b *castFixtureBackend) NewScreenController(windowID uint32) screencast.Controller {
	return screencast.NewController(windowID)
}

func (b *castFixtureBackend) NewVirtualDisplay(spec screencast.VirtualDisplaySpec) (screencast.VirtualDisplay, error) {
	return screencast.NewVirtualDisplay(spec)
}

func (b *castFixtureBackend) NewDisplayController(displayID uint32) screencast.Controller {
	return screencast.NewDisplayController(displayID)
}

func (b *castFixtureBackend) ScreenCastWindows(ctx context.Context) ([]screencast.Window, error) {
	return screencast.Windows(ctx)
}

// maybeCastBackend selects the cast-capable wrapper when -cast is set.
func maybeCastBackend(b *fixtureBackend, enabled bool) remote.Backend {
	if !enabled {
		return b
	}
	return &castFixtureBackend{b}
}
