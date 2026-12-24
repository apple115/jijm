// Package screencast captures and encodes the active Mac GUI session on demand.
package screencast

import (
	"context"
	"errors"
	"jijm/internal/core"
	"jijm/internal/model"
)

// ErrFrameDropped, FrameControl, Config, VirtualDisplaySpec, Region,
// Viewport, Frame, Window and App are defined in internal/model;
// aliased here for existing callers.
var ErrFrameDropped = model.ErrFrameDropped

type FrameControl = model.FrameControl

type Config = model.Config

type VirtualDisplaySpec = model.VirtualDisplaySpec

type VirtualDisplay = core.CastVirtualDisplay

type Region = model.Region

type Viewport = model.Viewport

type Frame = model.Frame

type Window = model.Window

type App = model.App

// NewVirtualDisplay creates an on-demand virtual display matching spec.
func NewVirtualDisplay(spec VirtualDisplaySpec) (VirtualDisplay, error) {
	return newVirtualDisplay(spec)
}

// ReconfigureVirtualDisplay resizes an existing live virtual display so a
// reconnect keeps one WindowServer display instead of leaking a new one.
func ReconfigureVirtualDisplay(vd VirtualDisplay, spec VirtualDisplaySpec) error {
	reconfigurable, ok := vd.(interface {
		Reconfigure(VirtualDisplaySpec) error
	})
	if !ok {
		return errors.New("virtual display cannot be reconfigured")
	}
	return reconfigurable.Reconfigure(spec)
}

func windowsWithPreview(windows []Window) []Window {
	visible := make([]Window, 0, len(windows))
	for _, window := range windows {
		if len(window.Preview) > 0 {
			visible = append(visible, window)
		}
	}
	return visible
}

type windowCandidate struct {
	ID     uint32
	Title  string
	Owner  string
	Width  int
	Height int
}

func selectWindowCandidates(candidates []windowCandidate, limit int) []windowCandidate {
	selected := make([]windowCandidate, 0, min(len(candidates), limit))
	seen := make(map[uint32]struct{}, len(candidates))
	for _, candidate := range candidates {
		if len(selected) >= limit {
			break
		}
		if candidate.ID == 0 || !capturableWindow(candidate) {
			continue
		}
		if _, exists := seen[candidate.ID]; exists {
			continue
		}
		seen[candidate.ID] = struct{}{}
		selected = append(selected, candidate)
	}
	return selected
}

func capturableWindow(candidate windowCandidate) bool {
	title, owner := trimWindowLabel(candidate.Title), trimWindowLabel(candidate.Owner)
	if title == "" || owner == "" || candidate.Width < 160 || candidate.Height < 90 {
		return false
	}
	switch owner {
	case "CursorUIViewService", "Universal Control", "ThemeWidgetControlViewService",
		"Open and Save Panel Service", "Window Server", "Dock", "Control Center":
		return false
	}
	for _, suffix := range []string{"ControlViewService", "Panel Service"} {
		if len(owner) >= len(suffix) && owner[len(owner)-len(suffix):] == suffix {
			return false
		}
	}
	return true
}

func trimWindowLabel(value string) string {
	start, end := 0, len(value)
	for start < end && isWindowSpace(value[start]) {
		start++
	}
	for end > start && isWindowSpace(value[end-1]) {
		end--
	}
	return value[start:end]
}

func isWindowSpace(value byte) bool {
	return value == ' ' || value == '\t' || value == '\n' || value == '\r'
}

var errUnsupported = errors.New("screen casting is unavailable on this platform")

// scaledViewportBitrate keeps the encoder's bits-per-pixel budget steady when
// a zoomed viewport only captures part of the source, instead of spending the
// full-frame bitrate on a small crop.
func scaledViewportBitrate(baseBitrate, fullWidth, fullHeight, width, height int) int {
	if baseBitrate <= 0 || fullWidth <= 0 || fullHeight <= 0 || width <= 0 || height <= 0 {
		return baseBitrate
	}
	if width >= fullWidth && height >= fullHeight {
		return baseBitrate
	}
	visible := float64(baseBitrate) * float64(width) * float64(height) /
		(float64(fullWidth) * float64(fullHeight))
	bitrate := int(visible)
	if bitrate > baseBitrate {
		bitrate = baseBitrate
	}
	if bitrate < 450_000 {
		bitrate = min(baseBitrate, 450_000)
	}
	return bitrate
}

// Capture streams the chosen source until ctx is canceled or a capture,
// encoding, or delivery error occurs. A delivery callback must honor ctx.
func Capture(ctx context.Context, config Config, deliver func(context.Context, Frame) error) error {
	if deliver == nil {
		return errors.New("screen cast delivery callback is required")
	}
	if config.FPS == 0 {
		config.FPS = 30
	}
	if config.Viewport != nil && !config.Viewport.Valid() {
		return errors.New("invalid screen cast viewport")
	}
	if config.MaxWidth == 0 {
		config.MaxWidth = 1920
	}
	if config.Bitrate == 0 {
		config.Bitrate = 4_000_000
		if config.Viewport != nil {
			pixels := config.Viewport.PixelsWide * config.Viewport.PixelsHigh
			config.Bitrate = min(4_000_000, max(450_000, pixels*3))
		}
	}
	if config.FPS < 1 || config.FPS > 60 || config.MaxWidth < 16 || config.MaxWidth > 3840 || config.Bitrate < 1 {
		return errors.New("invalid screen cast encoding configuration")
	}
	switch config.Codec {
	case "", "h264", "hevc":
	default:
		return errors.New("invalid screen cast codec")
	}
	return capture(ctx, config, deliver)
}
