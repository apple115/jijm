//go:build windows

package screencast

import (
	"context"
	"errors"
)

func CanControl() bool { return Available() }

func RequestControl() bool { return Available() }

type windowsController struct {
	windowID  uint32
	displayID uint32
	release   func()
}

func NewController(windowID uint32) Controller {
	if !Available() {
		return nil
	}
	return &windowsController{windowID: windowID, release: defaultSidecar.hold()}
}

func (c *windowsController) Send(input Input) error {
	if err := input.Validate(); err != nil {
		return err
	}
	return defaultSidecar.sendFireAndForget(wincastCommand{
		T:         "input",
		WindowID:  c.windowID,
		DisplayID: c.displayID,
		Input:     &input,
	})
}

func (c *windowsController) Close() {
	if c.release != nil {
		c.release()
		c.release = nil
	}
}

func FrontmostWindow() (Window, error) {
	release := defaultSidecar.hold()
	defer release()
	ev, err := defaultSidecar.call(context.Background(), wincastCommand{T: "frontmost_window"})
	if err != nil {
		return Window{}, err
	}
	if ev.Frontmost == nil {
		return Window{}, errors.New("no frontmost window")
	}
	return *ev.Frontmost, nil
}

func Applications(ctx context.Context) ([]App, error) {
	release := defaultSidecar.hold()
	defer release()
	ev, err := defaultSidecar.call(ctx, wincastCommand{T: "list_apps"})
	if err != nil {
		return nil, err
	}
	return ev.Apps, nil
}
