package remotedesktop

import (
	"github.com/egoist/mygo/ui"
)

type Protocol string

const (
	ProtocolRDP Protocol = "rdp"
	ProtocolVNC Protocol = "vnc"
)

type State string

const (
	StateIdle         State = "idle"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateError        State = "error"
	StateDisconnected State = "disconnected"
)

type ScaleMode string

const (
	ScaleFit    ScaleMode = "fit"
	ScaleNative ScaleMode = "native"
)

const (
	ButtonLeft   uint8 = 1 << 0
	ButtonRight  uint8 = 1 << 1
	ButtonMiddle uint8 = 1 << 2
)

type ConnectConfig struct {
	Protocol      Protocol
	Host          string
	Port          int
	Username      string
	Domain        string
	Password      string
	Width         int
	Height        int
	Scale         float64
	TrustedCertFP string
}

type CertPrompt struct {
	Host        string
	Port        int
	Fingerprint string
	Subject     string
	Mismatch    bool
	PreviousFP  string
}

type DirtyRect struct {
	X int
	Y int
	W int
	H int
}

func (r DirtyRect) Empty() bool { return r.W <= 0 || r.H <= 0 }

func (r DirtyRect) Clamp(maxW, maxH int) DirtyRect {
	if r.Empty() || maxW <= 0 || maxH <= 0 {
		return DirtyRect{}
	}
	x0, y0 := max(0, r.X), max(0, r.Y)
	x1, y1 := min(maxW, r.X+r.W), min(maxH, r.Y+r.H)
	if x1 <= x0 || y1 <= y0 {
		return DirtyRect{}
	}
	return DirtyRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (r DirtyRect) Union(o DirtyRect) DirtyRect {
	if r.Empty() {
		return o
	}
	if o.Empty() {
		return r
	}
	x0 := min(r.X, o.X)
	y0 := min(r.Y, o.Y)
	x1 := max(r.X+r.W, o.X+o.W)
	y1 := max(r.Y+r.H, o.Y+o.H)
	return DirtyRect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// SurfacePresenter receives decoded BGRA8888 frames and presents them at up to
// 60fps via a native GPU-backed view on macOS (IOSurface + CALayer) or a bitmap
// fallback on other platforms.
type SurfacePresenter interface {
	ui.PlatformView
	PresentBGRA(src []byte, w, h, stride int, dirty DirtyRect)
	SetScaleMode(mode ScaleMode)
	SetBackingScale(scale float64)
	FrameSize() (w, h int)
	FallbackBitmap() *ui.Bitmap
	Close()
}

type Callbacks struct {
	OnState      func(state State, errMsg string)
	OnCertPrompt func(prompt CertPrompt)
	OnClipboard  func(text string)
	OnFrame      func(w, h int)
}

// Session is the unified transport/protocol interface implemented by both the
// IronRDP sidecar client and the pure-Go VNC client.
type Session interface {
	SendPointer(x, y int, buttons uint8)
	SendWheel(x, y, dx, dy int)
	SendKey(scancode uint16, extended bool, keysym uint32, down bool)
	SendUnicode(r rune)
	SendCAD()
	Resize(w, h int, scale float64)
	SetClipboard(text string)
	ReleaseAllKeys()
	Close() error
}

// MapPointer maps a pointer position inside an element box (viewW x viewH) to
// remote desktop pixel coordinates [0, remoteW) x [0, remoteH).
func MapPointer(px, py, viewW, viewH float64, remoteW, remoteH int, mode ScaleMode) (rx, ry int, inside bool) {
	if viewW <= 0 || viewH <= 0 || remoteW <= 0 || remoteH <= 0 {
		return 0, 0, false
	}
	ox, oy, dw, dh := 0.0, 0.0, viewW, viewH
	if mode != ScaleNative {
		srcAspect := float64(remoteW) / float64(remoteH)
		dstAspect := viewW / viewH
		if srcAspect > dstAspect {
			dh = viewW / srcAspect
			oy = (viewH - dh) * 0.5
		} else {
			dw = viewH * srcAspect
			ox = (viewW - dw) * 0.5
		}
	}
	if px < ox || px > ox+dw || py < oy || py > oy+dh {
		// Clamp to bounds so drags near edges stay smooth.
		cx := min(max(px, ox), ox+dw)
		cy := min(max(py, oy), oy+dh)
		nx := (cx - ox) / dw
		ny := (cy - oy) / dh
		return clampInt(int(nx*float64(remoteW)), 0, remoteW-1), clampInt(int(ny*float64(remoteH)), 0, remoteH-1), false
	}
	nx := (px - ox) / dw
	ny := (py - oy) / dh
	return clampInt(int(nx*float64(remoteW)), 0, remoteW-1), clampInt(int(ny*float64(remoteH)), 0, remoteH-1), true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
