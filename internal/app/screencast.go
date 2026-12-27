package app

import (
	"context"

	"jijm/internal/screencast"
)

func (a *App) ScreenCastAvailable() bool { return screencast.Available() }

func (a *App) CaptureScreen(ctx context.Context, config screencast.Config, deliver func(context.Context, screencast.Frame) error) error {
	return screencast.Capture(ctx, config, deliver)
}

func (a *App) CanControlScreen() bool { return screencast.CanControl() }

func (a *App) NewScreenController(windowID uint32) screencast.Controller {
	return screencast.NewController(windowID)
}

func (a *App) NewVirtualDisplay(spec screencast.VirtualDisplaySpec) (screencast.VirtualDisplay, error) {
	return screencast.NewVirtualDisplay(spec)
}

func (a *App) NewDisplayController(displayID uint32) screencast.Controller {
	return screencast.NewDisplayController(displayID)
}

func (a *App) ScreenCastWindows(ctx context.Context) ([]screencast.Window, error) {
	return screencast.Windows(ctx)
}

func (a *App) WatchScreenCastCursor(ctx context.Context, onChange func(screencast.CursorShape)) {
	screencast.WatchCursor(ctx, onChange)
}
