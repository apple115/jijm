//go:build darwin && manual

// Manual end-to-end checks. They need a WindowServer session and, for capture,
// Screen Recording permission, so they stay out of the normal test run.
//
//	go test -tags manual -run TestManual -v ./internal/computer/native
package native

import (
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
)

// stripEncodingOffsets removes the argument frame offsets method_getTypeEncoding
// reports (for example "v40@0:8@16@24@?32") and leaves the bare type signature
// ("v@:@@@?") that objc_msgSend dispatch depends on.
func stripEncodingOffsets(encoding string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}
		return r
	}, encoding)
}

func TestManualPermissionsAndWindowList(t *testing.T) {
	backend := New()
	permissions := backend.Permissions()
	t.Logf("permissions: screen=%v accessibility=%v postEvent=%v",
		permissions.ScreenCapture, permissions.Accessibility, permissions.PostEvent)

	windows, err := backend.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	t.Logf("List returned %d normal windows", len(windows))
	shown := 0
	for _, window := range windows {
		if window.W < 100 || window.H < 100 {
			continue
		}
		t.Logf("id=%d pid=%d owner=%q name=%q bounds=%.0f,%.0f %.0fx%.0f onScreen=%v",
			window.ID, window.PID, window.Owner, window.Name,
			window.X, window.Y, window.W, window.H, window.OnScreen)
		shown++
		if shown == 10 {
			break
		}
	}
	if len(windows) == 0 {
		t.Fatal("no normal windows listed")
	}
}

func TestManualCaptureOneFrame(t *testing.T) {
	backend := New()
	permissions := backend.Permissions()
	if !permissions.ScreenCapture {
		t.Skip("Screen Recording is not granted for this test process; grant it and rerun")
	}

	windows, err := backend.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var target Window
	for _, window := range windows {
		if window.OnScreen && window.W >= 300 && window.H >= 200 &&
			window.Owner != "Window Server" && window.Owner != "Dock" {
			target = window
			break
		}
	}
	if target.ID == 0 {
		t.Skip("no suitable on-screen window to capture")
	}
	t.Logf("capturing window id=%d owner=%q bounds=%.0fx%.0f", target.ID, target.Owner, target.W, target.H)

	frames := make(chan Frame, 1)
	stop, err := backend.StartCapture(target.ID, 5, defaultMaxWidth, func(frame Frame) {
		select {
		case frames <- frame:
		default:
		}
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	defer stop()

	select {
	case frame := <-frames:
		t.Logf("FRAME width=%d height=%d seq=%d yStride=%d uvStride=%d yLen=%d uvLen=%d",
			frame.W, frame.H, frame.Seq, frame.YStride, frame.UVStride, len(frame.Y), len(frame.UV))
		if frame.W <= 0 || frame.H <= 0 {
			t.Fatalf("bad frame dimensions %dx%d", frame.W, frame.H)
		}
		cw, ch := (frame.W+1)/2, (frame.H+1)/2
		if frame.YStride < frame.W || len(frame.Y) != frame.YStride*frame.H {
			t.Fatalf("luma plane = %d bytes at stride %d, want %d rows of %d",
				len(frame.Y), frame.YStride, frame.H, frame.W)
		}
		if frame.UVStride < 2*cw || frame.UVStride%2 != 0 || len(frame.UV) != frame.UVStride*ch {
			t.Fatalf("chroma plane = %d bytes at stride %d, want %d rows of %d",
				len(frame.UV), frame.UVStride, ch, 2*cw)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("no frame within 20s")
	}
}

func TestManualLookupWindow(t *testing.T) {
	backend := New().(*backend)
	windows, err := backend.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(windows) == 0 {
		t.Skip("no windows to look up")
	}
	var lastErr error
	tried := 0
	for _, want := range windows {
		if tried == 20 {
			break
		}
		tried++
		got, err := backend.lookupWindow(want.ID)
		if err != nil {
			lastErr = err
			continue
		}
		if got.ID != want.ID || got.PID != want.PID || got.Owner != want.Owner ||
			got.X != want.X || got.Y != want.Y || got.W != want.W || got.H != want.H {
			t.Fatalf("lookup mismatch:\n got %+v\nwant %+v", got, want)
		}
		t.Logf("lookupWindow(%d) = %q %.0fx%.0f after %d attempts", got.ID, got.Owner, got.W, got.H, tried)
		return
	}
	t.Fatalf("lookup failed for %d windows: %v", tried, lastErr)
}

func TestManualScreenshotCaptureSurface(t *testing.T) {
	if _, err := screenCaptureKit(); err != nil {
		t.Fatalf("ScreenCaptureKit: %v", err)
	}
	for _, name := range []string{"SCShareableContent", "SCContentFilter", "SCStreamConfiguration", "SCScreenshotManager"} {
		if objcClass(name) == 0 {
			t.Fatalf("class %s missing", name)
		}
	}

	class := objcClass("SCScreenshotManager")
	if !respondsTo(objc.ID(class), selCaptureSampleBuffer) {
		t.Fatal("SCScreenshotManager does not respond to captureSampleBufferWithFilter:configuration:completionHandler:")
	}

	config := objc.ID(objc.GetClass("SCStreamConfiguration")).Send(selAlloc).Send(selInit)
	if config == 0 {
		t.Fatal("could not instantiate SCStreamConfiguration")
	}
	defer releaseObject(config)
	if !respondsTo(config, selSetWidth) {
		t.Fatal("SCStreamConfiguration does not respond to setWidth:")
	}
	if respondsTo(config, objc.RegisterName("jijmMissingSelector:")) {
		t.Fatal("respondsToSelector reported a missing selector as present")
	}
	config.Send(selSetWidth, int64(1280))
	config.Send(selSetHeight, int64(720))
	config.Send(selSetQueueDepth, int64(1))
	config.Send(selSetShowsCursor, false)
	config.Send(selSetPixelFormat, pixelFormatNV12)
	if respondsTo(config, selSetColorMatrix) {
		config.Send(selSetColorMatrix, cfKey(yuvMatrixBT709))
	}
	config.Send(selSetCapturesAudio, false)

	if got := objc.Send[int64](config, selWidth); got != 1280 {
		t.Fatalf("width = %d", got)
	}
	if got := objc.Send[int64](config, selHeight); got != 720 {
		t.Fatalf("height = %d", got)
	}
	if got := objc.Send[int64](config, selQueueDepth); got != 1 {
		t.Fatalf("queueDepth = %d", got)
	}
	if got := objc.Send[bool](config, objc.RegisterName("showsCursor")); got {
		t.Fatal("showsCursor = true")
	}
	if got := objc.Send[uint32](config, selPixelFormat); got != pixelFormatNV12 {
		t.Fatalf("pixelFormat = %#x", got)
	}
	if got := objc.Send[uintptr](config, objc.RegisterName("colorMatrix")); objcString(objc.ID(got)) != yuvMatrixBT709 {
		t.Fatalf("colorMatrix = %q, want %q", objcString(objc.ID(got)), yuvMatrixBT709)
	}

	// Verify the SDK class method encoding matches the ABI the poller
	// dispatches with: void, self, _cmd, filter, configuration, block.
	libobjc, err := openFramework("/usr/lib/libobjc.A.dylib")
	if err != nil {
		t.Fatalf("libobjc: %v", err)
	}
	var (
		classGetClassMethod   func(objc.Class, objc.SEL) uintptr
		methodGetTypeEncoding func(uintptr) string
	)
	if err := bindFunc(libobjc, "class_getClassMethod", &classGetClassMethod); err != nil {
		t.Fatalf("class_getClassMethod: %v", err)
	}
	if err := bindFunc(libobjc, "method_getTypeEncoding", &methodGetTypeEncoding); err != nil {
		t.Fatalf("method_getTypeEncoding: %v", err)
	}
	method := classGetClassMethod(class, selCaptureSampleBuffer)
	if method == 0 {
		t.Fatal("captureSampleBufferWithFilter:configuration:completionHandler: is not installed")
	}
	if encoding := stripEncodingOffsets(methodGetTypeEncoding(method)); encoding != "v@:@@@?" {
		t.Fatalf("capture method encoding = %q, want %q", encoding, "v@:@@@?")
	}

	// The poll interval and single-flight claim need no capture permission, so
	// they are part of this surface check.
	state := newCaptureState(func(Frame) { t.Error("stopped state delivered a frame") }, 0)
	if state.interval != 100*time.Millisecond {
		t.Fatalf("default poll interval = %v, want 100ms", state.interval)
	}
	if !state.beginCapture() {
		t.Fatal("first capture did not claim the in-flight slot")
	}
	if state.beginCapture() {
		t.Fatal("second capture claimed a busy in-flight slot")
	}
	state.endCapture()
	if !state.beginCapture() {
		t.Fatal("capture slot was not released")
	}
	state.endCapture()

	t.Log("ScreenCaptureKit classes, SCScreenshotManager method encoding, configuration and poll guards verified")
}

type cgPoint struct {
	X, Y float64
}

func TestManualEventABI(t *testing.T) {
	cg, err := coreGraphics()
	if err != nil {
		t.Fatalf("CoreGraphics: %v", err)
	}
	cf, err := coreFoundation()
	if err != nil {
		t.Fatalf("CoreFoundation: %v", err)
	}
	handle, err := openFramework(frameworkCoreGraphics)
	if err != nil {
		t.Fatalf("open CoreGraphics: %v", err)
	}
	var (
		getLocation       func(uintptr) cgPoint
		getWindowLocation func(uintptr) cgPoint
		getInteger        func(uintptr, uint32) int64
		getFlags          func(uintptr) uint64
		getUnicode        func(uintptr, uint64, *uint64, *uint16)
	)
	if err := bindFunc(handle, "CGEventGetLocation", &getLocation); err != nil {
		t.Fatalf("CGEventGetLocation: %v", err)
	}
	if err := bindFunc(handle, "CGEventGetIntegerValueField", &getInteger); err != nil {
		t.Fatalf("CGEventGetIntegerValueField: %v", err)
	}
	if err := bindFunc(handle, "CGEventGetFlags", &getFlags); err != nil {
		t.Fatalf("CGEventGetFlags: %v", err)
	}
	if err := bindFunc(handle, "CGEventKeyboardGetUnicodeString", &getUnicode); err != nil {
		t.Fatalf("CGEventKeyboardGetUnicodeString: %v", err)
	}
	hasWindowLocation := bindFunc(handle, "CGEventGetWindowLocation", &getWindowLocation) == nil

	mouse := cg.eventCreateMouse(0, eventLeftMouseDown, 123.5, 456.25, 0)
	if mouse == 0 {
		t.Fatal("CGEventCreateMouseEvent failed")
	}
	defer cf.release(mouse)
	cg.eventSetIntegerValueField(mouse, fieldWindowNumber, 4242)
	cg.eventSetIntegerValueField(mouse, fieldMouseEventSubtype, mouseEventSubtypeWindow)
	if got := getInteger(mouse, fieldWindowNumber); got != 4242 {
		t.Fatalf("window number = %d", got)
	}
	if got := getInteger(mouse, fieldMouseEventSubtype); got != 3 {
		t.Fatalf("mouse subtype = %d", got)
	}
	point := getLocation(mouse)
	if point.X != 123.5 || point.Y != 456.25 {
		t.Fatalf("mouse location = %v", point)
	}
	if hasWindowLocation {
		cg.eventSetWindowLocation(mouse, 10.5, 20.25)
		local := getWindowLocation(mouse)
		if local.X != 10.5 || local.Y != 20.25 {
			t.Fatalf("window location = %v", local)
		}
	} else {
		t.Log("CGEventGetWindowLocation unavailable; setter not round-tripped")
	}

	key := cg.eventCreateKeyboard(0, 36, true)
	if key == 0 {
		t.Fatal("CGEventCreateKeyboardEvent failed")
	}
	defer cf.release(key)
	cg.eventSetFlags(key, flagShift|flagCommand)
	if got := getFlags(key); got != flagShift|flagCommand {
		t.Fatalf("flags = %#x", got)
	}
	payload := utf16Payload("hé😀")
	cg.eventKeyboardSetUnicode(key, uint64(len(payload)), &payload[0])
	out := make([]uint16, len(payload)+8)
	var actual uint64
	getUnicode(key, uint64(len(out)), &actual, &out[0])
	if actual != uint64(len(payload)) {
		t.Fatalf("unicode length actual=%d want=%d", actual, len(payload))
	}
	for i, want := range payload {
		if out[i] != want {
			t.Fatalf("unicode[%d] = %#x, want %#x", i, out[i], want)
		}
	}

	scroll := cg.eventCreateScrollWheel(0, scrollEventUnitPixel, 2, -8, 12, 0)
	if scroll == 0 {
		t.Fatal("CGEventCreateScrollWheelEvent2 failed")
	}
	defer cf.release(scroll)
	cg.eventSetLocation(scroll, 300.5, 400.25)
	point = getLocation(scroll)
	if point.X != 300.5 || point.Y != 400.25 {
		t.Fatalf("scroll location = %v", point)
	}
	// kCGScrollWheelEventPointDeltaAxis1/2 for pixel-unit scrolling.
	if got := getInteger(scroll, 96); got != -8 {
		t.Fatalf("scroll vertical delta = %d, want -8", got)
	}
	if got := getInteger(scroll, 97); got != 12 {
		t.Fatalf("scroll horizontal delta = %d, want 12", got)
	}
	t.Log("CGEvent mouse, keyboard, Unicode, flags and scroll round-trips verified")
}

func TestManualSkyLightDiscovery(t *testing.T) {
	sl, err := skyLight()
	if err != nil {
		t.Skipf("SkyLight unavailable: %v", err)
	}
	connection := sl.mainConnectionID()
	t.Logf("SLSMainConnectionID = %d", connection)

	windows, err := New().List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(windows) == 0 {
		t.Skip("no windows")
	}
	target := windows[0]
	psn, err := processSerialNumber(sl, connection, target)
	if err != nil {
		t.Logf("process serial number unavailable without a GUI connection (expected): %v", err)
		return
	}
	t.Logf("PSN for pid %d window %d = % x", target.PID, target.ID, psn)
}
