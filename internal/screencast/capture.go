// Package screencast captures and encodes the active Mac GUI session on demand.
package screencast

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// ErrFrameDropped is returned by a delivery callback to drop the encoded
// frame instead of writing it; the next captured frame is encoded as a
// keyframe because later pictures reference the dropped one.
var ErrFrameDropped = errors.New("screencast: frame dropped by delivery pacing")

// keyFrameRequestInterval throttles RequestKeyFrame calls so a struggling
// receiver cannot force a keyframe storm.
const keyFrameRequestInterval = 500 * time.Millisecond

// FrameControl carries delivery-side requests into the capture loop, which
// is the only goroutine that talks to the encoder. RequestKeyFrame is safe
// for concurrent use; the capture loop consumes requests between frames.
type FrameControl struct {
	force          atomic.Bool
	desiredBitrate atomic.Int64
	mu             sync.Mutex
	last           time.Time
	now            func() time.Time
}

// RequestKeyFrame asks the capture loop to encode its next frame as a
// keyframe. Requests inside keyFrameRequestInterval of the previous one
// are folded into it.
func (c *FrameControl) RequestKeyFrame() {
	if c == nil {
		return
	}
	c.mu.Lock()
	now := c.nowTime()
	if !c.last.IsZero() && now.Sub(c.last) < keyFrameRequestInterval {
		c.mu.Unlock()
		return
	}
	c.last = now
	c.mu.Unlock()
	c.force.Store(true)
}

// PendingKeyFrameRequest reports whether a keyframe request is waiting to
// be consumed by the capture loop.
func (c *FrameControl) PendingKeyFrameRequest() bool {
	return c != nil && c.force.Load()
}

// ConsumeKeyFrameRequest reports and clears a pending keyframe request.
// Capture backends that drive their own encode loop call it before each
// frame, exactly like the built-in capture loop does.
func (c *FrameControl) ConsumeKeyFrameRequest() bool {
	return c != nil && c.force.Swap(false)
}

// SetBitrateBps asks the capture loop to retune the encoder's average
// bitrate. The zero value is ignored; the last call before the next frame
// wins.
func (c *FrameControl) SetBitrateBps(bps int) {
	if c == nil || bps < 1 {
		return
	}
	c.desiredBitrate.Store(int64(bps))
}

// DesiredBitrateBps reports the most recently requested bitrate, or zero
// when none is pending.
func (c *FrameControl) DesiredBitrateBps() int {
	if c == nil {
		return 0
	}
	return int(c.desiredBitrate.Load())
}

// TakeBitrateBps consumes a pending bitrate retune: it returns the
// requested bitrate when it differs from the encoder's current one.
func (c *FrameControl) TakeBitrateBps(current int) (int, bool) {
	if c == nil {
		return current, false
	}
	next := int(c.desiredBitrate.Swap(0))
	if next < 1 || next == current {
		return current, false
	}
	return next, true
}

func (c *FrameControl) nowTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Config selects a capture source and an encoding budget. A zero WindowID
// selects the display named by DisplayID, or the main display when both are
// zero.
type Config struct {
	WindowID  uint32
	DisplayID uint32
	FPS       int
	MaxWidth  int
	Bitrate   int
	Viewport  *Viewport

	// Control, when set, lets the delivery side request keyframes from the
	// capture loop (see FrameControl).
	Control *FrameControl

	// Codec selects the hardware encoder: "" or "h264" for H.264, "hevc"
	// for HEVC with automatic fallback to H.264 when no HEVC session can
	// be created. The codec actually produced is reported per frame.
	Codec string
}

// VirtualDisplaySpec describes an on-demand virtual display sized for the client.
type VirtualDisplaySpec struct {
	Width  int `json:"width"`
	Height int `json:"height"`
	Scale  int `json:"scale,omitempty"`
}

func (s VirtualDisplaySpec) normalized() VirtualDisplaySpec {
	if s.Scale == 0 {
		s.Scale = 2
	}
	return s
}

func (s VirtualDisplaySpec) Valid() bool {
	s = s.normalized()
	if s.Scale < 1 || s.Scale > 2 {
		return false
	}
	if s.Width < 320 || s.Width > 3840 || s.Height < 320 || s.Height > 3840 {
		return false
	}
	return s.Width*s.Scale <= 4096 && s.Height*s.Scale <= 4096
}

// VirtualDisplay owns a temporary virtual display attached to the desktop
// session until Close is called.
type VirtualDisplay interface {
	DisplayID() uint32
	Close()
}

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

// Region is expressed in fractions of the original source, from the top left.
type Region struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (r Region) IsFull() bool {
	return r == (Region{Width: 1, Height: 1})
}

type Viewport struct {
	Region     Region `json:"region"`
	PixelsWide int    `json:"pixels_wide"`
	PixelsHigh int    `json:"pixels_high"`
}

func (v Viewport) Valid() bool {
	r := v.Region
	return r.X >= 0 && r.Y >= 0 && r.Width >= 0.15 && r.Height >= 0.15 &&
		r.X+r.Width <= 1 && r.Y+r.Height <= 1 &&
		v.PixelsWide >= 16 && v.PixelsWide <= 3840 && v.PixelsHigh >= 16 && v.PixelsHigh <= 3840
}

func (v Viewport) dimensions(width, height float64) (int, int) {
	scale := math.Min(1, math.Min(float64(v.PixelsWide)/width, float64(v.PixelsHigh)/height))
	return max(16, int(width*scale)&^1), max(16, int(height*scale)&^1)
}

// Frame is an AVCC access unit in the codec named by MediaType ("video/h264"
// or "video/hevc"). Keyframes include their parameter sets first: SPS/PPS
// for H.264, VPS/SPS/PPS for HEVC, each length-prefixed with uint16 BE.
type Frame struct {
	Data          []byte
	Width, Height int
	Keyframe      bool
	Region        *Region
	SourceAspect  float64
	MediaType     string
}

// Window is an on-screen window offered by the Mac GUI as a capture source.
type Window struct {
	ID      uint32 `json:"id"`
	Title   string `json:"title"`
	Owner   string `json:"owner"`
	Preview []byte `json:"preview,omitempty"`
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

// App is an installed or running macOS application offered by the phone's
// app picker. BundleID is the stable identifier used to launch or reopen it.
type App struct {
	BundleID string `json:"bundle_id"`
	Name     string `json:"name"`
	Icon     []byte `json:"icon,omitempty"`
	Running  bool   `json:"running"`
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
