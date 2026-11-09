//go:build darwin

package app

import (
	"jijm/internal/computer"
	"jijm/internal/computer/native"
)

// nativeComputerBackend adapts the purego macOS backend to the manager's
// platform-neutral types. Only the three methods whose signatures differ are
// overridden; the embedded backend supplies the identical ones.
type nativeComputerBackend struct {
	native.Backend
}

var _ computer.Backend = nativeComputerBackend{}

func init() {
	computerBackendFactory = newNativeComputerBackend
}

func newNativeComputerBackend() computer.Backend {
	return nativeComputerBackend{Backend: native.New()}
}

func (b nativeComputerBackend) Permissions() computer.Permissions {
	return computerPermissions(b.Backend.Permissions())
}

func (b nativeComputerBackend) List() ([]computer.Window, error) {
	windows, err := b.Backend.List()
	if err != nil {
		return nil, err
	}
	converted := make([]computer.Window, len(windows))
	for i, window := range windows {
		converted[i] = computerWindow(window)
	}
	return converted, nil
}

func (b nativeComputerBackend) StartCapture(windowID uint32, fps, maxWidth int, onFrame func(computer.Frame)) (func(), error) {
	return b.Backend.StartCapture(windowID, fps, maxWidth, func(frame native.Frame) {
		onFrame(computerFrame(frame))
	})
}

func computerPermissions(p native.Permissions) computer.Permissions {
	return computer.Permissions{
		ScreenCapture: p.ScreenCapture,
		Accessibility: p.Accessibility,
		PostEvent:     p.PostEvent,
	}
}

func computerWindow(w native.Window) computer.Window {
	return computer.Window{
		ID:       w.ID,
		PID:      w.PID,
		Owner:    w.Owner,
		Name:     w.Name,
		X:        w.X,
		Y:        w.Y,
		W:        w.W,
		H:        w.H,
		OnScreen: w.OnScreen,
	}
}

func computerFrame(f native.Frame) computer.Frame {
	return computer.Frame{
		Y: f.Y, UV: f.UV, YStride: f.YStride, UVStride: f.UVStride,
		W: f.W, H: f.H, Seq: f.Seq,
	}
}
