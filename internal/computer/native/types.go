//go:build darwin

// Package native provides a cgo-free macOS computer-control backend built on
// purego. It lists windows with CoreGraphics, captures one window at a time
// with ScreenCaptureKit, and posts input through CGEventPostToPid.
//
// Frames are RGBA. Window coordinates accepted by Click and Scroll are
// normalized to 0..1 of the captured window frame.
package native

// Permissions reports the three macOS privacy grants the backend needs.
// ScreenCapture covers ScreenCaptureKit; Accessibility covers AXIsProcessTrusted;
// PostEvent covers synthesized event delivery to other processes.
type Permissions struct {
	ScreenCapture bool
	Accessibility bool
	PostEvent     bool
}

// Window is a normal application window discovered through CoreGraphics.
// X, Y, W and H are in screen points with the origin at the top-left of the
// main display.
type Window struct {
	ID       uint32
	PID      int32
	Owner    string
	Name     string
	X, Y     float64
	W, H     float64
	OnScreen bool
}

// Frame is one decoded capture frame. Pix is RGBA with len(Pix) == W*H*4.
// Seq increases with every delivered frame.
type Frame struct {
	Pix  []byte
	W, H int
	Seq  uint64
}

// Backend is the macOS computer-control surface. Implementations are safe for
// concurrent use except that StartCapture owns a single window stream per call.
type Backend interface {
	Permissions() Permissions
	RequestScreenCapture() bool
	List() ([]Window, error)
	StartCapture(windowID uint32, fps, maxWidth int, onFrame func(Frame)) (stop func(), err error)
	Focus(windowID uint32) error
	Click(windowID uint32, x, y float64, button string, clicks int) error
	Scroll(windowID uint32, x, y, dx, dy float64) error
	Type(windowID uint32, text string, enter bool) error
	Key(windowID uint32, keyCode int, mods []string, text string) error
}

// New returns the macOS backend. It does not prompt for permissions.
func New() Backend {
	return &backend{}
}

type backend struct{}

var _ Backend = (*backend)(nil)
