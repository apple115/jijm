//go:build darwin

package app

import (
	"testing"

	"jijm/internal/computer"
	"jijm/internal/computer/native"
)

// fakeNativeBackend stands in for the purego backend, so conversion and
// forwarding are checked without a display, a window or permissions.
type fakeNativeBackend struct {
	perms   native.Permissions
	windows []native.Window

	startID  uint32
	startFPS int
	startMax int
	onFrame  func(native.Frame)
	stops    int

	focusID uint32

	clickID     uint32
	clickX      float64
	clickY      float64
	clickButton string
	clickCount  int

	scrollID           uint32
	scrollX, scrollY   float64
	scrollDX, scrollDY float64

	typeID    uint32
	typeText  string
	typeEnter bool

	keyID   uint32
	keyCode int
	keyMods []string
	keyText string
}

func (f *fakeNativeBackend) Permissions() native.Permissions { return f.perms }

func (f *fakeNativeBackend) RequestScreenCapture() bool { return true }

func (f *fakeNativeBackend) List() ([]native.Window, error) {
	return append([]native.Window(nil), f.windows...), nil
}

func (f *fakeNativeBackend) StartCapture(windowID uint32, fps, maxWidth int, onFrame func(native.Frame)) (func(), error) {
	f.startID, f.startFPS, f.startMax, f.onFrame = windowID, fps, maxWidth, onFrame
	return func() { f.stops++ }, nil
}

func (f *fakeNativeBackend) Focus(windowID uint32) error {
	f.focusID = windowID
	return nil
}

func (f *fakeNativeBackend) Click(windowID uint32, x, y float64, button string, clicks int) error {
	f.clickID, f.clickX, f.clickY, f.clickButton, f.clickCount = windowID, x, y, button, clicks
	return nil
}

func (f *fakeNativeBackend) Scroll(windowID uint32, x, y, dx, dy float64) error {
	f.scrollID, f.scrollX, f.scrollY, f.scrollDX, f.scrollDY = windowID, x, y, dx, dy
	return nil
}

func (f *fakeNativeBackend) Type(windowID uint32, text string, enter bool) error {
	f.typeID, f.typeText, f.typeEnter = windowID, text, enter
	return nil
}

func (f *fakeNativeBackend) Key(windowID uint32, keyCode int, mods []string, text string) error {
	f.keyID, f.keyCode, f.keyMods, f.keyText = windowID, keyCode, append([]string(nil), mods...), text
	return nil
}

func TestNativeComputerBackendConversions(t *testing.T) {
	fake := &fakeNativeBackend{
		perms: native.Permissions{ScreenCapture: true, Accessibility: false, PostEvent: true},
		windows: []native.Window{
			{ID: 7, PID: 9, Owner: "Safari", Name: "Docs", X: 1.5, Y: 2.5, W: 100, H: 50, OnScreen: true},
		},
	}
	backend := nativeComputerBackend{Backend: fake}

	if got, want := backend.Permissions(), (computer.Permissions{ScreenCapture: true, PostEvent: true}); got != want {
		t.Fatalf("permissions = %+v, want %+v", got, want)
	}
	windows, err := backend.List()
	if err != nil {
		t.Fatal(err)
	}
	want := computer.Window{ID: 7, PID: 9, Owner: "Safari", Name: "Docs", X: 1.5, Y: 2.5, W: 100, H: 50, OnScreen: true}
	if len(windows) != 1 || windows[0] != want {
		t.Fatalf("windows = %+v, want %+v", windows, want)
	}

	var frame computer.Frame
	stop, err := backend.StartCapture(7, 10, computer.MaxCaptureWidth, func(f computer.Frame) { frame = f })
	if err != nil {
		t.Fatal(err)
	}
	if fake.startID != 7 || fake.startFPS != 10 || fake.startMax != computer.MaxCaptureWidth {
		t.Fatalf("capture = %d, %d fps, max %d", fake.startID, fake.startFPS, fake.startMax)
	}
	fake.onFrame(native.Frame{
		Y: []byte{1, 2, 3, 4}, UV: []byte{5, 6},
		YStride: 4, UVStride: 2, W: 2, H: 2, Seq: 9,
	})
	if frame.W != 2 || frame.H != 2 || frame.Seq != 9 ||
		len(frame.Y) != 4 || frame.Y[2] != 3 ||
		len(frame.UV) != 2 || frame.UV[1] != 6 ||
		frame.YStride != 4 || frame.UVStride != 2 {
		t.Fatalf("frame = %+v", frame)
	}
	stop()
	if fake.stops != 1 {
		t.Fatalf("stops = %d", fake.stops)
	}
}

func TestNativeComputerBackendForwardsInput(t *testing.T) {
	fake := &fakeNativeBackend{}
	backend := nativeComputerBackend{Backend: fake}

	if err := backend.Focus(7); err != nil {
		t.Fatal(err)
	}
	if err := backend.Click(7, 0.25, 0.75, "right", 2); err != nil {
		t.Fatal(err)
	}
	if err := backend.Scroll(7, 0.5, 0.5, 10, -20); err != nil {
		t.Fatal(err)
	}
	if err := backend.Type(7, "hi", true); err != nil {
		t.Fatal(err)
	}
	if err := backend.Key(7, 8, []string{"command"}, "c"); err != nil {
		t.Fatal(err)
	}

	if fake.focusID != 7 {
		t.Fatalf("focus = %d", fake.focusID)
	}
	if fake.clickID != 7 || fake.clickX != 0.25 || fake.clickY != 0.75 || fake.clickButton != "right" || fake.clickCount != 2 {
		t.Fatalf("click = %+v", fake)
	}
	if fake.scrollID != 7 || fake.scrollX != 0.5 || fake.scrollY != 0.5 || fake.scrollDX != 10 || fake.scrollDY != -20 {
		t.Fatalf("scroll = %+v", fake)
	}
	if fake.typeID != 7 || fake.typeText != "hi" || !fake.typeEnter {
		t.Fatalf("type = %+v", fake)
	}
	if fake.keyID != 7 || fake.keyCode != 8 || len(fake.keyMods) != 1 || fake.keyMods[0] != "command" || fake.keyText != "c" {
		t.Fatalf("key = %+v", fake)
	}
}

func TestNativeComputerBackendFactory(t *testing.T) {
	if _, ok := newNativeComputerBackend().(nativeComputerBackend); !ok {
		t.Fatalf("newNativeComputerBackend returned %T", newNativeComputerBackend())
	}
	if _, ok := computerBackendFactory().(nativeComputerBackend); !ok {
		t.Fatalf("computerBackendFactory returned %T, want the native adapter", computerBackendFactory())
	}
}
