package model

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var ErrFrameDropped = errors.New("screencast: frame dropped by delivery pacing")

const keyFrameRequestInterval = 500 * time.Millisecond

type FrameControl struct {
	force          atomic.Bool
	desiredBitrate atomic.Int64
	frameSkipMod   atomic.Int64
	frameCounter   atomic.Uint64
	mu             sync.Mutex
	last           time.Time
	now            func() time.Time

	// EncodeGate, when set, reports whether a frame of the given
	// estimated size should be encoded at all right now. Set by the
	// delivery layer (pacer) so capture can skip encoding frames that
	// pacing would certainly drop, instead of wasting encoder work.
	EncodeGate func(estimatedBytes int) bool
}

// SetFrameSkipMod sets frame-rate adaptation: keep 1 of every mod
// frames (1 = keep all). Driven by receiver queue-delay reports.
func (c *FrameControl) SetFrameSkipMod(mod int) {
	if c == nil {
		return
	}
	if mod < 1 {
		mod = 1
	}
	c.frameSkipMod.Store(int64(mod))
}

// FrameSkipMod returns the active frame-skip modulus (1 = keep all frames).
func (c *FrameControl) FrameSkipMod() int {
	if c == nil {
		return 1
	}
	if mod := int(c.frameSkipMod.Load()); mod > 1 {
		return mod
	}
	return 1
}

// ShouldSkipFrame reports whether the next non-keyframe should be
// skipped pre-encode under frame-rate adaptation. Skipped frames
// never enter the encoder, so the P-chain stays intact.
func (c *FrameControl) ShouldSkipFrame() bool {
	if c == nil {
		return false
	}
	mod := c.frameSkipMod.Load()
	if mod <= 1 {
		return false
	}
	return c.frameCounter.Add(1)%uint64(mod) != 0
}

// ShouldEncode consults EncodeGate; a nil gate or nil control allows.
func (c *FrameControl) ShouldEncode(estimatedBytes int) bool {
	if c == nil || c.EncodeGate == nil {
		return true
	}
	return c.EncodeGate(estimatedBytes)
}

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

func (c *FrameControl) PendingKeyFrameRequest() bool {
	return c != nil && c.force.Load()
}

func (c *FrameControl) ConsumeKeyFrameRequest() bool {
	return c != nil && c.force.Swap(false)
}

func (c *FrameControl) SetBitrateBps(bps int) {
	if c == nil || bps < 1 {
		return
	}
	c.desiredBitrate.Store(int64(bps))
}

func (c *FrameControl) DesiredBitrateBps() int {
	if c == nil {
		return 0
	}
	return int(c.desiredBitrate.Load())
}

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

type Config struct {
	WindowID   uint32
	DisplayID  uint32
	FPS        int
	MaxWidth   int
	Bitrate    int
	Viewport   *Viewport
	HideCursor bool

	Control *FrameControl

	Codec string
}

type CursorShape struct {
	Seed   int32   `json:"seed,omitempty"`
	PNG    []byte  `json:"png,omitempty"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	HotX   float64 `json:"hot_x"`
	HotY   float64 `json:"hot_y"`
	Scale  float64 `json:"scale"`
	Hidden bool    `json:"hidden,omitempty"`
}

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

type Frame struct {
	Data          []byte
	Width, Height int
	Keyframe      bool
	Region        *Region
	SourceAspect  float64
	MediaType     string
}

type Window struct {
	ID      uint32 `json:"id"`
	Title   string `json:"title"`
	Owner   string `json:"owner"`
	Preview []byte `json:"preview,omitempty"`
}

type App struct {
	BundleID string `json:"bundle_id"`
	Name     string `json:"name"`
	Icon     []byte `json:"icon,omitempty"`
	Running  bool   `json:"running"`
}

type Input struct {
	Action    string    `json:"action"`
	Seq       uint64    `json:"seq,omitempty"`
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

	ReceivedFrames   int `json:"received_frames,omitempty"`
	SeqGaps          int `json:"seq_gaps,omitempty"`
	Freezes          int `json:"freezes,omitempty"`
	KeyframeRequests int `json:"keyframe_requests,omitempty"`
	WindowMS         int `json:"window_ms,omitempty"`
	// Frame-age statistics for the window (sender pack timestamp to
	// receiver arrival, ms). AgeMinMS is a rolling minimum baseline;
	// senders/controllers subtract it to cancel clock skew.
	AgeMinMS int `json:"age_min_ms,omitempty"`
	AgeP95MS int `json:"age_p95_ms,omitempty"`
	// Datagram RTX request: frame seq and missing chunk indices
	// (castHeaderDatagramIdx 0xffff means the header datagram).
	RtxSeq     uint64 `json:"rtx_seq,omitempty"`
	RtxMissing []int  `json:"rtx_missing,omitempty"`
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
	"delete": {117, 0}, "home": {115, 0}, "end": {119, 0}, "pageup": {116, 0}, "pagedown": {121, 0},
	"f1": {122, 0}, "f2": {120, 0}, "f3": {99, 0}, "f4": {118, 0}, "f5": {96, 0}, "f6": {97, 0},
	"f7": {98, 0}, "f8": {100, 0}, "f9": {101, 0}, "f10": {109, 0}, "f11": {103, 0}, "f12": {111, 0},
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
