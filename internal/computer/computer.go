// Package computer captures a window of this Mac and forwards input to it.
//
// Coordinates are normalized to the captured window: x and y are 0 at the
// window's top-left and 1 at its bottom-right, so a caller never has to know
// the display scale. Manager.Scroll takes normalized deltas and converts them
// to window points before calling the backend, as synthesized wheel events
// use pixel units.
//
// A key's modifiers are named as macOS names them: "control", "option",
// "shift" and "command". Key codes are macOS virtual key codes.
package computer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"

	"jijm/internal/computer/capturelog"
)

// MaxCaptureWidth is the widest capture Mirror asks for, in pixels. The
// backend samples the window at its native backing pixels (pointPixelScale)
// and only shrinks a window wider than this ceiling, so a Retina window keeps
// enough detail for the panel's zoom instead of being resampled from a
// 1280-wide frame.
const MaxCaptureWidth = 2560

var (
	// ErrUnavailable means this build has no backend that can capture or
	// control windows, as on a machine or platform without the native one.
	ErrUnavailable = errors.New("computer: unavailable")
	// ErrNoWindow means no window is mirrored, so input has nowhere to go.
	ErrNoWindow = errors.New("computer: no mirrored window")
	// ErrPermission means a permission the action needs is not granted.
	ErrPermission = errors.New("computer: permission not granted")
	// ErrUnknownWindow means Mirror named a window the latest list does not
	// contain, for example because it closed since the phone refreshed.
	ErrUnknownWindow = errors.New("computer: unknown window")
)

// Permissions is what the system lets the app do.
type Permissions struct {
	ScreenCapture bool
	Accessibility bool
	PostEvent     bool
}

// Window is one capturable window.
type Window struct {
	ID    uint32
	PID   int32
	Owner string
	Name  string
	// X, Y, W and H are the window's frame in display points.
	X, Y, W, H float64
	OnScreen   bool
}

// Frame is one captured picture in NV12: Y is the luma plane and UV the
// interleaved Cb and Cr plane, both in video range with BT.709 coefficients.
// Strides are the planes' row lengths in bytes, padding included. The slices
// belong to the frame once it is delivered and must not be modified after
// that.
type Frame struct {
	Y, UV             []byte
	YStride, UVStride int
	W, H              int
	Seq               uint64
}

// Backend is the platform's capture and input implementation.
type Backend interface {
	Permissions() Permissions
	RequestScreenCapture() bool
	List() ([]Window, error)
	StartCapture(windowID uint32, fps, maxWidth int, onFrame func(Frame)) (stop func(), err error)
	Focus(windowID uint32) error
	Click(windowID uint32, x, y float64, button string, clicks int) error
	// Scroll's x and y are normalized; dx and dy are window points.
	Scroll(windowID uint32, x, y, dx, dy float64) error
	Type(windowID uint32, text string, enter bool) error
	Key(windowID uint32, keyCode int, mods []string, text string) error
}

// Unavailable is the backend of a build without native capture.
type Unavailable struct{}

func (Unavailable) Permissions() Permissions { return Permissions{} }

func (Unavailable) RequestScreenCapture() bool { return false }

func (Unavailable) List() ([]Window, error) { return nil, ErrUnavailable }

func (Unavailable) StartCapture(uint32, int, int, func(Frame)) (func(), error) {
	return nil, ErrUnavailable
}

func (Unavailable) Focus(uint32) error { return ErrUnavailable }

func (Unavailable) Click(uint32, float64, float64, string, int) error { return ErrUnavailable }

func (Unavailable) Scroll(uint32, float64, float64, float64, float64) error { return ErrUnavailable }

func (Unavailable) Type(uint32, string, bool) error { return ErrUnavailable }

func (Unavailable) Key(uint32, int, []string, string) error { return ErrUnavailable }

// Manager owns a Backend and at most one capture at a time. Every method is
// safe to call from any goroutine; capture frames arrive on the backend's
// goroutine and LatestFrame hands the newest to the UI.
type Manager struct {
	backend Backend

	// ops serializes capture lifetime changes, so a Mirror and a ClearMirror
	// cannot interleave their stop and start. mu guards the state below and
	// is never held across a backend call that may block.
	ops sync.Mutex
	mu  sync.Mutex

	// stopped is set by Stop and cleared by Start. A manager made by
	// NewManager is usable without an explicit Start, but a stopped one
	// never starts a capture.
	stopped bool
	windows []Window

	mirror *Window
	stop   func()
	// gen is bumped whenever the capture changes, so a frame delivered
	// after ClearMirror or Stop is dropped.
	gen uint64

	frame Frame
	seq   uint64

	// pointer is where the last click landed, in normalized coordinates.
	// Scroll uses it because its API has no position of its own.
	pointerX, pointerY float64

	lastErr string

	// Diagnostic counters for storeFrame, reset when a capture starts.
	storeDrops    atomic.Uint64
	storeAccepted atomic.Uint64
}

// NewManager returns a manager for backend. A nil backend means Unavailable.
func NewManager(backend Backend) *Manager {
	if backend == nil {
		backend = Unavailable{}
	}
	return &Manager{backend: backend, pointerX: 0.5, pointerY: 0.5}
}

// Start marks the manager usable. Capture only starts with Mirror.
func (m *Manager) Start() {
	m.mu.Lock()
	m.stopped = false
	m.mu.Unlock()
}

// Stop stops any capture and forgets its window. The manager can Start
// again.
func (m *Manager) Stop() {
	m.ops.Lock()
	defer m.ops.Unlock()
	m.mu.Lock()
	stop := m.stop
	m.stop = nil
	m.mirror = nil
	m.frame = Frame{}
	m.gen++
	m.stopped = true
	m.windows = nil
	m.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// List returns the capturable windows and keeps them for Mirror's lookup.
func (m *Manager) List(ctx context.Context) ([]Window, error) {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	windows, err := m.backend.List()
	if err != nil {
		m.setErr(err)
		return nil, err
	}
	copied := append([]Window(nil), windows...)
	m.mu.Lock()
	m.windows = copied
	m.lastErr = ""
	// Keep the mirrored window's frame fresh: a moved or resized window
	// must not leave the panel mapping against stale bounds.
	if m.mirror != nil {
		for _, w := range copied {
			if w.ID == m.mirror.ID {
				updated := w
				m.mirror = &updated
				break
			}
		}
	}
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]Window(nil), copied...), nil
}

// Mirror starts capturing windowID at 10 fps, at its native backing size up
// to MaxCaptureWidth pixels wide, and makes it the window input acts on.
func (m *Manager) Mirror(ctx context.Context, windowID uint32) error {
	ctx = contextOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.ops.Lock()
	defer m.ops.Unlock()

	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	if stopped {
		return ErrNoWindow
	}

	m.mu.Lock()
	if m.mirror != nil && m.mirror.ID == windowID && m.stop != nil {
		m.mu.Unlock()
		return nil
	}
	window, found := findWindow(m.windows, windowID)
	m.mu.Unlock()
	if !found {
		windows, err := m.backend.List()
		if err != nil {
			m.setErr(err)
			return err
		}
		copied := append([]Window(nil), windows...)
		m.mu.Lock()
		m.windows = copied
		m.lastErr = ""
		m.mu.Unlock()
		window, found = findWindow(copied, windowID)
		if !found {
			err := fmt.Errorf("%w: %d", ErrUnknownWindow, windowID)
			m.setErr(err)
			return err
		}
	}

	if !m.backend.Permissions().ScreenCapture {
		if !m.backend.RequestScreenCapture() {
			err := fmt.Errorf("%w: screen recording", ErrPermission)
			m.setErr(err)
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// Replace an earlier capture before starting the new one.
	m.mu.Lock()
	oldStop := m.stop
	m.stop = nil
	m.mirror = nil
	m.frame = Frame{}
	m.gen++
	gen := m.gen
	m.mu.Unlock()
	if oldStop != nil {
		oldStop()
	}

	// Diagnostics are enabled by the sentinel file, checked once per capture.
	capturelog.Check()
	m.storeDrops.Store(0)
	m.storeAccepted.Store(0)

	stop, err := m.backend.StartCapture(windowID, 10, MaxCaptureWidth, func(frame Frame) {
		m.storeFrame(gen, frame)
	})
	if err != nil {
		m.setErr(err)
		return err
	}
	m.mu.Lock()
	if gen != m.gen {
		m.mu.Unlock()
		if stop != nil {
			stop()
		}
		return ErrNoWindow
	}
	mirrored := window
	m.mirror = &mirrored
	m.stop = stop
	m.lastErr = ""
	m.mu.Unlock()
	return nil
}

// ClearMirror stops the capture of the mirrored window, if any.
func (m *Manager) ClearMirror() {
	m.ops.Lock()
	defer m.ops.Unlock()
	m.mu.Lock()
	stop := m.stop
	m.stop = nil
	m.mirror = nil
	m.frame = Frame{}
	m.gen++
	m.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// Window returns the window input acts on.
func (m *Manager) Window() (Window, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mirror == nil {
		return Window{}, false
	}
	return *m.mirror, true
}

// Status returns the permissions and, when something is wrong, a short
// explanation. An empty string means nothing needs attention.
func (m *Manager) Status() (Permissions, string) {
	switch m.backend.(type) {
	case Unavailable, *Unavailable:
		return m.backend.Permissions(), ErrUnavailable.Error()
	}
	perms := m.backend.Permissions()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mirror != nil {
		return perms, "mirroring " + windowName(*m.mirror)
	}
	if m.lastErr != "" {
		return perms, m.lastErr
	}
	switch {
	case !perms.ScreenCapture:
		return perms, "screen recording permission is required"
	case !perms.Accessibility:
		return perms, "accessibility permission is required"
	}
	return perms, ""
}

// Click clicks the normalized point (x, y) of the mirrored window. The
// pointer is remembered for Scroll.
func (m *Manager) Click(ctx context.Context, x, y float64, button string, clicks int) error {
	id, err := m.inputWindow(ctx)
	if err != nil {
		return err
	}
	x, y = clamp01(x), clamp01(y)
	m.mu.Lock()
	m.pointerX, m.pointerY = x, y
	m.mu.Unlock()
	if err := m.backend.Focus(id); err != nil {
		return err
	}
	return m.backend.Click(id, x, y, button, max(1, clicks))
}

// Scroll scrolls the mirrored window by normalized deltas at the point of
// the last click, or its center before one. The deltas reach the backend in
// window points.
func (m *Manager) Scroll(ctx context.Context, dx, dy float64) error {
	m.mu.Lock()
	x, y := m.pointerX, m.pointerY
	m.mu.Unlock()
	return m.ScrollAt(ctx, x, y, dx, dy)
}

// ScrollAt scrolls the mirrored window by normalized deltas at the given
// normalized point, and remembers the point for later Scroll calls. The
// phone drags at the place it wants to scroll, so it passes the position
// with every gesture; the MCP tool keeps the click-then-scroll behavior.
func (m *Manager) ScrollAt(ctx context.Context, x, y, dx, dy float64) error {
	id, err := m.inputWindow(ctx)
	if err != nil {
		return err
	}
	x, y = clamp01(x), clamp01(y)
	m.mu.Lock()
	var width, height float64
	if m.mirror != nil {
		width, height = m.mirror.W, m.mirror.H
	}
	m.mu.Unlock()
	if err := m.backend.Focus(id); err != nil {
		return err
	}
	if err := m.backend.Scroll(id, x, y, finite(dx)*width, finite(dy)*height); err != nil {
		return err
	}
	m.mu.Lock()
	m.pointerX, m.pointerY = x, y
	m.mu.Unlock()
	return nil
}

// Type types text into the mirrored window, then Enter when enter is set.
func (m *Manager) Type(ctx context.Context, text string, enter bool) error {
	id, err := m.inputWindow(ctx)
	if err != nil {
		return err
	}
	if err := m.backend.Focus(id); err != nil {
		return err
	}
	return m.backend.Type(id, text, enter)
}

// Keys presses a key of the mirrored window.
func (m *Manager) Keys(ctx context.Context, keyCode int, mods []string, text string) error {
	id, err := m.inputWindow(ctx)
	if err != nil {
		return err
	}
	if err := m.backend.Focus(id); err != nil {
		return err
	}
	return m.backend.Key(id, keyCode, append([]string(nil), mods...), text)
}

// LatestFrame returns the newest frame, and whether there is one. Its planes
// are read-only and stay valid after later frames.
func (m *Manager) LatestFrame() (Frame, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.frame.W <= 0 || m.frame.H <= 0 {
		return Frame{}, false
	}
	return m.frame, true
}

func (m *Manager) inputWindow(ctx context.Context) (uint32, error) {
	if err := contextOrBackground(ctx).Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mirror == nil {
		return 0, ErrNoWindow
	}
	return m.mirror.ID, nil
}

// minFrameSize is the smallest width or height worth publishing. ScreenCaptureKit
// sends tiny placeholder buffers for idle or blank streams.
const minFrameSize = 8

func (m *Manager) storeFrame(gen uint64, frame Frame) {
	debug := capturelog.Enabled()
	if frame.W < minFrameSize || frame.H < minFrameSize {
		if debug && capturelog.Sampled(m.storeDrops.Add(1)) {
			capturelog.Logf("mgr-store drop=minSize frameGen=%d w=%d h=%d seq=%d", gen, frame.W, frame.H, frame.Seq)
		}
		return
	}
	if !frame.valid() {
		if debug && capturelog.Sampled(m.storeDrops.Add(1)) {
			capturelog.Logf("mgr-store drop=planes frameGen=%d w=%d h=%d seq=%d yStride=%d uvStride=%d yLen=%d uvLen=%d",
				gen, frame.W, frame.H, frame.Seq, frame.YStride, frame.UVStride, len(frame.Y), len(frame.UV))
		}
		return
	}
	m.mu.Lock()
	if gen != m.gen {
		mgrGen := m.gen
		m.mu.Unlock()
		if debug && capturelog.Sampled(m.storeDrops.Add(1)) {
			capturelog.Logf("mgr-store drop=gen frameGen=%d mgrGen=%d w=%d h=%d seq=%d",
				gen, mgrGen, frame.W, frame.H, frame.Seq)
		}
		return
	}
	if frame.Seq > m.seq {
		m.seq = frame.Seq
	} else {
		m.seq++
	}
	frame.Seq = m.seq
	m.frame = frame
	seq := m.seq
	m.mu.Unlock()
	if debug {
		if accepted := m.storeAccepted.Add(1); accepted%100 == 0 {
			capturelog.Logf("mgr-store accepted mseq=%d w=%d h=%d seq=%d", seq, frame.W, frame.H, frame.Seq)
		}
	}
}

func (m *Manager) setErr(err error) {
	if err == nil {
		err = errors.New("computer: unknown error")
	}
	m.mu.Lock()
	m.lastErr = err.Error()
	m.mu.Unlock()
}

func findWindow(windows []Window, id uint32) (Window, bool) {
	for _, w := range windows {
		if w.ID == id {
			return w, true
		}
	}
	return Window{}, false
}

func windowName(w Window) string {
	if w.Name != "" {
		return w.Name
	}
	if w.Owner != "" {
		return w.Owner
	}
	return fmt.Sprintf("window %d", w.ID)
}

func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return min(1, max(0, v))
}

func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
