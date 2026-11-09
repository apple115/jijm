package computer

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
)

var _ Backend = Unavailable{}

type clickCall struct {
	id     uint32
	x, y   float64
	button string
	clicks int
}

type scrollCall struct {
	id           uint32
	x, y, dx, dy float64
}

type keyCall struct {
	id      uint32
	keyCode int
	mods    []string
	text    string
}

type typeCall struct {
	id    uint32
	text  string
	enter bool
}

// fakeBackend records calls and lets a test deliver frames.
type fakeBackend struct {
	mu sync.Mutex

	perms        Permissions
	requestOK    bool
	requestCalls int
	windows      []Window
	listErr      error
	startErr     error

	captureID  uint32
	captureFPS int
	captureMax int
	onFrame    func(Frame)
	stopCalls  int

	focusIDs []uint32
	clicks   []clickCall
	scrolls  []scrollCall
	types    []typeCall
	keys     []keyCall
}

func (f *fakeBackend) Permissions() Permissions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.perms
}

func (f *fakeBackend) RequestScreenCapture() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requestCalls++
	return f.requestOK
}

func (f *fakeBackend) List() ([]Window, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]Window(nil), f.windows...), nil
}

func (f *fakeBackend) StartCapture(windowID uint32, fps, maxWidth int, onFrame func(Frame)) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return nil, f.startErr
	}
	f.captureID, f.captureFPS, f.captureMax, f.onFrame = windowID, fps, maxWidth, onFrame
	return func() {
		f.mu.Lock()
		f.stopCalls++
		f.mu.Unlock()
	}, nil
}

func (f *fakeBackend) Focus(windowID uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.focusIDs = append(f.focusIDs, windowID)
	return nil
}

func (f *fakeBackend) Click(windowID uint32, x, y float64, button string, clicks int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clicks = append(f.clicks, clickCall{id: windowID, x: x, y: y, button: button, clicks: clicks})
	return nil
}

func (f *fakeBackend) Scroll(windowID uint32, x, y, dx, dy float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scrolls = append(f.scrolls, scrollCall{id: windowID, x: x, y: y, dx: dx, dy: dy})
	return nil
}

func (f *fakeBackend) Type(windowID uint32, text string, enter bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.types = append(f.types, typeCall{id: windowID, text: text, enter: enter})
	return nil
}

func (f *fakeBackend) Key(windowID uint32, keyCode int, mods []string, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, keyCall{id: windowID, keyCode: keyCode, mods: append([]string(nil), mods...), text: text})
	return nil
}

func (f *fakeBackend) emit(frame Frame) {
	f.mu.Lock()
	onFrame := f.onFrame
	f.mu.Unlock()
	if onFrame != nil {
		onFrame(frame)
	}
}

func (f *fakeBackend) snapshot() (focus []uint32, clicks []clickCall, scrolls []scrollCall, types []typeCall, keys []keyCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uint32(nil), f.focusIDs...), append([]clickCall(nil), f.clicks...),
		append([]scrollCall(nil), f.scrolls...), append([]typeCall(nil), f.types...),
		append([]keyCall(nil), f.keys...)
}

func testFrame(w, h int, seq uint64) Frame {
	cw, ch := (w+1)/2, (h+1)/2
	return Frame{
		Y: make([]byte, w*h), UV: make([]byte, 2*cw*ch),
		YStride: w, UVStride: 2 * cw, W: w, H: h, Seq: seq,
	}
}

func testManager(t *testing.T, f *fakeBackend) *Manager {
	t.Helper()
	m := NewManager(f)
	m.Start()
	t.Cleanup(m.Stop)
	return m
}

func TestUnavailableBackend(t *testing.T) {
	var b Backend = Unavailable{}
	if b.Permissions() != (Permissions{}) {
		t.Fatal("unavailable backend reported permissions")
	}
	if b.RequestScreenCapture() {
		t.Fatal("unavailable backend requested capture")
	}
	if _, err := b.List(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("List error = %v", err)
	}
	if _, err := b.StartCapture(1, 10, MaxCaptureWidth, func(Frame) {}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("StartCapture error = %v", err)
	}
	for name, err := range map[string]error{
		"focus": b.Focus(1), "click": b.Click(1, 0, 0, "left", 1),
		"scroll": b.Scroll(1, 0, 0, 0, 0), "type": b.Type(1, "x", false),
		"key": b.Key(1, 36, nil, ""),
	} {
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s error = %v", name, err)
		}
	}

	m := NewManager(Unavailable{})
	perms, status := m.Status()
	if perms != (Permissions{}) || status == "" {
		t.Fatalf("Status = %+v, %q", perms, status)
	}
	if _, err := m.List(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("manager List error = %v", err)
	}
}

func TestManagerMirrorStartsCaptureAndPublishesFrames(t *testing.T) {
	f := &fakeBackend{
		perms:   Permissions{ScreenCapture: true, Accessibility: true},
		windows: []Window{{ID: 7, PID: 12, Owner: "Safari", Name: "Docs", W: 100, H: 50, OnScreen: true}},
	}
	m := testManager(t, f)

	if err := m.Mirror(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	id, fps, maxWidth := f.captureID, f.captureFPS, f.captureMax
	f.mu.Unlock()
	if id != 7 || fps != 10 || maxWidth != MaxCaptureWidth {
		t.Fatalf("capture = window %d, %d fps, max %d", id, fps, maxWidth)
	}
	w, ok := m.Window()
	if !ok || w.ID != 7 || w.Name != "Docs" {
		t.Fatalf("Window = %+v, %v", w, ok)
	}
	if _, ok := m.LatestFrame(); ok {
		t.Fatal("a frame exists before one arrived")
	}

	f.emit(testFrame(16, 9, 4))
	frame, ok := m.LatestFrame()
	if !ok || frame.W != 16 || frame.H != 9 || len(frame.Y) != 16*9 || len(frame.UV) != 2*8*5 {
		t.Fatalf("LatestFrame = %+v, %v", frame, ok)
	}
	if frame.Seq != 4 {
		t.Fatalf("seq = %d, want the backend's 4", frame.Seq)
	}

	// A backend that leaves Seq zero gets the manager's count.
	f.emit(testFrame(16, 9, 0))
	if frame, _ = m.LatestFrame(); frame.Seq != 5 {
		t.Fatalf("seq = %d, want 5", frame.Seq)
	}

	// A frame whose planes do not hold its picture is ignored, keeping the
	// last good one.
	f.emit(Frame{Y: []byte{1, 2, 3}, UV: []byte{4}, YStride: 8, UVStride: 8, W: 8, H: 8})
	if frame, _ = m.LatestFrame(); frame.W != 16 || frame.H != 9 {
		t.Fatalf("bad frame replaced the picture: %dx%d", frame.W, frame.H)
	}

	// A frame with an odd chroma stride cannot be shown as NV12.
	odd := testFrame(16, 9, 9)
	odd.UVStride = 15
	f.emit(odd)
	if frame, _ = m.LatestFrame(); frame.W != 16 || frame.H != 9 {
		t.Fatalf("odd chroma stride replaced the picture: %dx%d", frame.W, frame.H)
	}

	// Placeholder buffers below minFrameSize must not replace the picture.
	f.emit(testFrame(2, 2, 11))
	if frame, _ = m.LatestFrame(); frame.W != 16 || frame.H != 9 {
		t.Fatalf("placeholder frame replaced the picture: %dx%d", frame.W, frame.H)
	}

	// A published frame's planes are its own: the next frame must not
	// overwrite them, as the GPU may borrow them until the next update.
	first := testFrame(16, 9, 12)
	for i := range first.Y {
		first.Y[i] = 1
	}
	f.emit(first)
	published, ok := m.LatestFrame()
	if !ok {
		t.Fatal("the first frame was not published")
	}
	second := testFrame(16, 9, 13)
	for i := range second.Y {
		second.Y[i] = 2
	}
	f.emit(second)
	if got, _ := m.LatestFrame(); got.Seq != 13 {
		t.Fatalf("newest seq = %d, want 13", got.Seq)
	}
	for i, value := range published.Y {
		if value != 1 {
			t.Fatalf("published luma byte %d = %d, want 1", i, value)
		}
	}

	m.ClearMirror()
	if _, ok := m.Window(); ok {
		t.Fatal("ClearMirror kept the window")
	}
	if _, ok := m.LatestFrame(); ok {
		t.Fatal("ClearMirror kept the frame")
	}
	f.mu.Lock()
	stops := f.stopCalls
	f.mu.Unlock()
	if stops != 1 {
		t.Fatalf("stop calls = %d", stops)
	}
	// A callback that races past ClearMirror must not resurrect the frame.
	f.emit(testFrame(16, 9, 9))
	if _, ok := m.LatestFrame(); ok {
		t.Fatal("a late frame was installed")
	}
}

func TestManagerMirrorFindsWindowsAndRequiresScreenCapture(t *testing.T) {
	f := &fakeBackend{
		perms:   Permissions{ScreenCapture: false, Accessibility: true},
		windows: []Window{{ID: 3, Name: "Terminal", W: 80, H: 40}},
	}
	m := testManager(t, f)
	err := m.Mirror(context.Background(), 3)
	if !errors.Is(err, ErrPermission) {
		t.Fatalf("Mirror error = %v", err)
	}
	f.mu.Lock()
	requests, captureID := f.requestCalls, f.captureID
	f.mu.Unlock()
	if requests != 1 || captureID != 0 {
		t.Fatalf("requests = %d, capture = %d", requests, captureID)
	}

	f.mu.Lock()
	f.requestOK = true
	f.mu.Unlock()
	if err := m.Mirror(context.Background(), 3); err != nil {
		t.Fatal(err)
	}
	if w, ok := m.Window(); !ok || w.ID != 3 {
		t.Fatalf("Window = %+v, %v", w, ok)
	}

	// A window not in the cached list is looked up again, and a missing
	// one is an error rather than a silent capture of nothing.
	f.mu.Lock()
	f.windows = append(f.windows, Window{ID: 4, Name: "Notes"})
	f.mu.Unlock()
	if err := m.Mirror(context.Background(), 4); err != nil {
		t.Fatal(err)
	}
	if w, _ := m.Window(); w.ID != 4 {
		t.Fatalf("mirrored window = %+v", w)
	}
	if err := m.Mirror(context.Background(), 99); err == nil {
		t.Fatal("Mirror accepted a missing window")
	}
}

func TestManagerInputRequiresAndTargetsTheMirror(t *testing.T) {
	f := &fakeBackend{
		perms:   Permissions{ScreenCapture: true, Accessibility: true},
		windows: []Window{{ID: 5, Name: "Editor", W: 200, H: 100}},
	}
	m := testManager(t, f)
	ctx := context.Background()

	for name, err := range map[string]error{
		"click":  m.Click(ctx, 0.5, 0.5, "left", 1),
		"scroll": m.Scroll(ctx, 0.1, 0.1),
		"type":   m.Type(ctx, "hi", false),
		"keys":   m.Keys(ctx, 36, nil, ""),
	} {
		if !errors.Is(err, ErrNoWindow) {
			t.Fatalf("%s error = %v, want ErrNoWindow", name, err)
		}
	}

	if err := m.Mirror(ctx, 5); err != nil {
		t.Fatal(err)
	}
	// Values outside the window clamp, and a zero click count means one.
	if err := m.Click(ctx, 1.5, -0.5, "right", 0); err != nil {
		t.Fatal(err)
	}
	// Scroll goes to the last click's point in the mirrored window.
	if err := m.Scroll(ctx, 0.25, -0.5); err != nil {
		t.Fatal(err)
	}
	if err := m.Type(ctx, "hello", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Keys(ctx, 36, []string{"command"}, ""); err != nil {
		t.Fatal(err)
	}

	focus, clicks, scrolls, types, keys := f.snapshot()
	if len(focus) != 4 {
		t.Fatalf("focus calls = %d", len(focus))
	}
	for _, id := range focus {
		if id != 5 {
			t.Fatalf("focused window %d", id)
		}
	}
	if len(clicks) != 1 {
		t.Fatalf("clicks = %+v", clicks)
	}
	if c := clicks[0]; c.id != 5 || c.x != 1 || c.y != 0 || c.button != "right" || c.clicks != 1 {
		t.Fatalf("click = %+v", c)
	}
	if len(scrolls) != 1 {
		t.Fatalf("scrolls = %+v", scrolls)
	}
	// Normalized deltas reach the backend in window points (200×100).
	if s := scrolls[0]; s.id != 5 || s.x != 1 || s.y != 0 || s.dx != 50 || s.dy != -50 {
		t.Fatalf("scroll = %+v", s)
	}
	if len(types) != 1 || types[0].id != 5 || types[0].text != "hello" || !types[0].enter {
		t.Fatalf("types = %+v", types)
	}
	if len(keys) != 1 || keys[0].id != 5 || keys[0].keyCode != 36 || len(keys[0].mods) != 1 || keys[0].mods[0] != "command" {
		t.Fatalf("keys = %+v", keys)
	}

	m.ClearMirror()
	if err := m.Click(ctx, 0.5, 0.5, "left", 1); !errors.Is(err, ErrNoWindow) {
		t.Fatalf("click after ClearMirror = %v", err)
	}
}

func TestManagerScrollAtTargetsItsPointAndRemembersIt(t *testing.T) {
	f := &fakeBackend{
		perms:   Permissions{ScreenCapture: true, Accessibility: true},
		windows: []Window{{ID: 5, Name: "Editor", W: 200, H: 100}},
	}
	m := testManager(t, f)
	ctx := context.Background()

	if err := m.ScrollAt(ctx, 0.5, 0.5, 0.1, 0.1); !errors.Is(err, ErrNoWindow) {
		t.Fatalf("ScrollAt without a mirror = %v, want ErrNoWindow", err)
	}
	if err := m.Mirror(ctx, 5); err != nil {
		t.Fatal(err)
	}
	// The dragged point and deltas reach the backend, not the last click.
	if err := m.ScrollAt(ctx, 0.75, 0.25, -0.5, 0.25); err != nil {
		t.Fatal(err)
	}
	// Plain Scroll reuses ScrollAt's point.
	if err := m.Scroll(ctx, 0.1, 0.1); err != nil {
		t.Fatal(err)
	}
	// x and y clamp; non-finite deltas become zero.
	if err := m.ScrollAt(ctx, 2, -1, math.NaN(), math.Inf(1)); err != nil {
		t.Fatal(err)
	}

	_, _, scrolls, _, _ := f.snapshot()
	if len(scrolls) != 3 {
		t.Fatalf("scrolls = %+v", scrolls)
	}
	if want := (scrollCall{id: 5, x: 0.75, y: 0.25, dx: -100, dy: 25}); scrolls[0] != want {
		t.Fatalf("ScrollAt = %+v, want %+v", scrolls[0], want)
	}
	if want := (scrollCall{id: 5, x: 0.75, y: 0.25, dx: 20, dy: 10}); scrolls[1] != want {
		t.Fatalf("Scroll = %+v, want %+v", scrolls[1], want)
	}
	if want := (scrollCall{id: 5, x: 1, y: 0, dx: 0, dy: 0}); scrolls[2] != want {
		t.Fatalf("clamped ScrollAt = %+v, want %+v", scrolls[2], want)
	}
}

func TestManagerListAndStop(t *testing.T) {
	f := &fakeBackend{
		perms:   Permissions{ScreenCapture: true, Accessibility: true},
		windows: []Window{{ID: 1, Name: "One"}, {ID: 2, Name: "Two"}},
	}
	m := testManager(t, f)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.List(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("List error = %v", err)
	}

	windows, err := m.List(context.Background())
	if err != nil || len(windows) != 2 {
		t.Fatalf("List = %+v, %v", windows, err)
	}
	if perms, status := m.Status(); !perms.ScreenCapture || !perms.Accessibility || status != "" {
		t.Fatalf("Status = %+v, %q", perms, status)
	}
	if err := m.Mirror(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if _, status := m.Status(); status == "" {
		t.Fatal("Status does not mention the mirror")
	}

	f.mu.Lock()
	f.listErr = errors.New("listing failed")
	f.mu.Unlock()
	if _, err := m.List(context.Background()); err == nil {
		t.Fatal("List hid the backend error")
	}
	if _, status := m.Status(); status == "" {
		t.Fatal("Status hid the list error")
	}

	m.Stop()
	if _, ok := m.Window(); ok {
		t.Fatal("Stop kept the window")
	}
	f.mu.Lock()
	stops := f.stopCalls
	f.mu.Unlock()
	if stops != 1 {
		t.Fatalf("Stop stop calls = %d", stops)
	}
	if err := m.Mirror(context.Background(), 1); !errors.Is(err, ErrNoWindow) {
		t.Fatalf("Mirror after Stop = %v", err)
	}
}

func TestManagerStatusNamesMissingPermissions(t *testing.T) {
	f := &fakeBackend{perms: Permissions{ScreenCapture: true, Accessibility: false}}
	m := NewManager(f)
	perms, status := m.Status()
	if !perms.ScreenCapture || perms.Accessibility || status == "" {
		t.Fatalf("Status = %+v, %q", perms, status)
	}
}
