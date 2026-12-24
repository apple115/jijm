package model

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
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

func (s VirtualDisplaySpec) Normalized() VirtualDisplaySpec {
	if s.Scale == 0 {
		s.Scale = 2
	}
	return s
}

func (s VirtualDisplaySpec) Valid() bool {
	s = s.Normalized()
	if s.Scale < 1 || s.Scale > 2 {
		return false
	}
	if s.Width < 320 || s.Width > 3840 || s.Height < 320 || s.Height > 3840 {
		return false
	}
	return s.Width*s.Scale <= 4096 && s.Height*s.Scale <= 4096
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

func (v Viewport) Dimensions(width, height float64) (int, int) {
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

// App is an installed or running macOS application offered by the phone's
// app picker. BundleID is the stable identifier used to launch or reopen it.
type App struct {
	BundleID string `json:"bundle_id"`
	Name     string `json:"name"`
	Icon     []byte `json:"icon,omitempty"`
	Running  bool   `json:"running"`
}

// Input is an action against the current screen, with pointer coordinates
// normalized to the displayed source.
type Input struct {
	Action    string    `json:"action"`
	X         float64   `json:"x,omitempty"`
	Y         float64   `json:"y,omitempty"`
	DX        float64   `json:"dx,omitempty"`
	DY        float64   `json:"dy,omitempty"`
	Text      string    `json:"text,omitempty"`
	Key       string    `json:"key,omitempty"`
	Modifiers uint8     `json:"modifiers,omitempty"`
	Viewport  *Viewport `json:"viewport,omitempty"`
	WindowID  uint32    `json:"window_id,omitempty"`
	BundleID  string    `json:"bundle_id,omitempty"`

	// Delivery statistics for the "cast_stats" action, reported by the
	// viewer over a measurement window so the host can adapt the encoding
	// bitrate. They are not pointer/keyboard input and never reach a
	// Controller.
	ReceivedFrames   int `json:"received_frames,omitempty"`
	SeqGaps          int `json:"seq_gaps,omitempty"`
	Freezes          int `json:"freezes,omitempty"`
	KeyframeRequests int `json:"keyframe_requests,omitempty"`
	WindowMS         int `json:"window_ms,omitempty"`
}

func (input Input) Validate() error {
	switch input.Action {
	case "move", "down", "drag", "up", "click", "click2", "double", "right", "scroll":
		if math.IsNaN(input.X) || math.IsNaN(input.Y) ||
			input.X < 0 || input.X > 1 || input.Y < 0 || input.Y > 1 ||
			math.IsNaN(input.DX) || math.IsNaN(input.DY) || math.Abs(input.DX) > 500 || math.Abs(input.DY) > 500 {
			return errors.New("invalid screen cast pointer coordinates")
		}
	case "text":
		if len(input.Text) == 0 || len(input.Text) > 4096 || !utf8.ValidString(input.Text) {
			return errors.New("invalid screen cast text")
		}
	case "key":
		_, err := input.ResolvedKey()
		return err
	case "show_window":
		if input.WindowID == 0 {
			return errors.New("invalid screen cast window")
		}
	case "open_app":
		if len(input.BundleID) == 0 || len(input.BundleID) > 256 {
			return errors.New("invalid screen cast application")
		}
	default:
		return errors.New("unknown screen cast input")
	}
	return nil
}

type KeyEvent struct {
	Code  uint16
	Flags uint64
}

const command = 1 << 20

func (input Input) ResolvedKey() (KeyEvent, error) {
	key, ok := screenKeys[input.Key]
	if !ok || input.Modifiers > 15 {
		return KeyEvent{}, errors.New("invalid screen cast key or modifiers")
	}
	for bit, mask := range []uint64{1 << 18, 1 << 17, 1 << 19, command} {
		if input.Modifiers&(1<<bit) != 0 {
			key.Flags |= mask
		}
	}
	return key, nil
}

var screenKeys = map[string]KeyEvent{
	"enter": {36, 0}, "backspace": {51, 0}, "esc": {53, 0}, "tab": {48, 0},
	"left": {123, 0}, "right": {124, 0}, "down": {125, 0}, "up": {126, 0},
	"cmd+a": {0, command}, "cmd+c": {8, command}, "cmd+v": {9, command}, "cmd+z": {6, command},
	"a": {0, 0}, "s": {1, 0}, "d": {2, 0}, "f": {3, 0}, "h": {4, 0}, "g": {5, 0},
	"z": {6, 0}, "x": {7, 0}, "c": {8, 0}, "v": {9, 0}, "b": {11, 0}, "q": {12, 0},
	"w": {13, 0}, "e": {14, 0}, "r": {15, 0}, "y": {16, 0}, "t": {17, 0},
	"1": {18, 0}, "2": {19, 0}, "3": {20, 0}, "4": {21, 0}, "6": {22, 0}, "5": {23, 0},
	"=": {24, 0}, "9": {25, 0}, "7": {26, 0}, "-": {27, 0}, "8": {28, 0}, "0": {29, 0},
	"]": {30, 0}, "o": {31, 0}, "u": {32, 0}, "[": {33, 0}, "i": {34, 0}, "p": {35, 0},
	"l": {37, 0}, "j": {38, 0}, "'": {39, 0}, "k": {40, 0}, ";": {41, 0}, "\\": {42, 0},
	",": {43, 0}, "/": {44, 0}, "n": {45, 0}, "m": {46, 0}, ".": {47, 0}, " ": {49, 0}, "`": {50, 0},
}
