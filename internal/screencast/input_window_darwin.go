//go:build darwin && !ios

package screencast

import (
	"errors"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

type windowInputAPI struct {
	copyInfo    func(uint32, uint32) objc.ID
	postToPID   func(int32, unsafe.Pointer)
	setLocation func(unsafe.Pointer, float64, float64)
	createAXApp func(int32) unsafe.Pointer
	copyAXValue func(unsafe.Pointer, objc.ID, *unsafe.Pointer) int32
	axWindowID  func(unsafe.Pointer, *uint32) int32
	setAXValue  func(unsafe.Pointer, objc.ID, unsafe.Pointer) int32
	axAction    func(unsafe.Pointer, objc.ID) int32
	axValueMake func(int32, unsafe.Pointer) unsafe.Pointer
	axValueGet  func(unsafe.Pointer, int32, unsafe.Pointer) uint8
}

var loadWindowInput = sync.OnceValues(func() (*windowInputAPI, error) {
	api := new(windowInputAPI)
	cg, err := openFramework(frameworkCoreGraphics)
	if err != nil {
		return nil, err
	}
	if err := bindFunc(cg, "CGWindowListCopyWindowInfo", &api.copyInfo); err != nil {
		return nil, err
	}
	sky, err := openFramework("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight")
	if err != nil {
		return nil, err
	}
	if err := bindFunc(sky, "SLEventPostToPid", &api.postToPID); err != nil {
		return nil, err
	}
	if err := bindFunc(sky, "CGEventSetWindowLocation", &api.setLocation); err != nil {
		return nil, err
	}
	if ax, err := openFramework("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices"); err == nil {
		_ = bindFunc(ax, "AXUIElementCreateApplication", &api.createAXApp)
		_ = bindFunc(ax, "AXUIElementCopyAttributeValue", &api.copyAXValue)
		_ = bindFunc(ax, "AXUIElementSetAttributeValue", &api.setAXValue)
		_ = bindFunc(ax, "AXUIElementPerformAction", &api.axAction)
		_ = bindFunc(ax, "AXValueCreate", &api.axValueMake)
		_ = bindFunc(ax, "AXValueGetValue", &api.axValueGet)
		_ = bindFunc(ax, "_AXUIElementGetWindow", &api.axWindowID)
	}
	return api, nil
})

type windowInput struct {
	api *windowInputAPI
	id  uint32
	pid int32
}

func newWindowInput(id uint32) *windowInput {
	api, err := loadWindowInput()
	if err != nil {
		return nil
	}
	w := &windowInput{id: id, api: api}
	pid, bounds := w.lookup()
	if pid <= 0 || bounds.Width <= 1 || bounds.Height <= 1 {
		return nil
	}
	w.pid = pid
	return w
}

func (w *windowInput) lookup() (pid int32, bounds cgRect) {
	withPool(func() {
		const includingWindow = 1 << 3
		list := w.api.copyInfo(includingWindow, w.id)
		if list == 0 {
			return
		}
		defer releaseObject(list)
		if objc.Send[uint64](list, objc.RegisterName("count")) == 0 {
			return
		}
		info := list.Send(objc.RegisterName("objectAtIndex:"), 0)
		value := func(dict objc.ID, key string) objc.ID {
			string := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), key)
			return dict.Send(objc.RegisterName("objectForKey:"), string)
		}
		if objc.Send[uint32](value(info, "kCGWindowNumber"), objc.RegisterName("unsignedIntValue")) != w.id ||
			objc.Send[int32](value(info, "kCGWindowLayer"), objc.RegisterName("intValue")) != 0 {
			return
		}
		pid = objc.Send[int32](value(info, "kCGWindowOwnerPID"), objc.RegisterName("intValue"))
		frame := value(info, "kCGWindowBounds")
		number := func(key string) float64 {
			return objc.Send[float64](value(frame, key), objc.RegisterName("doubleValue"))
		}
		bounds = cgRect{X: number("X"), Y: number("Y"), Width: number("Width"), Height: number("Height")}
	})
	return pid, bounds
}

func (w *windowInput) currentBounds() cgRect {
	pid, bounds := w.lookup()
	if pid != w.pid {
		return cgRect{}
	}
	return bounds
}

func (w *windowInput) acceptsKeys() (matches bool) {
	api := w.api
	if api.createAXApp == nil || api.copyAXValue == nil || api.axWindowID == nil {
		return false
	}
	withPool(func() {
		capture, err := loadCapture()
		if err != nil {
			return
		}
		app := api.createAXApp(w.pid)
		if app == nil {
			return
		}
		defer capture.release(app)
		attribute := objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), "AXFocusedWindow")
		var focused unsafe.Pointer
		if api.copyAXValue(app, attribute, &focused) != 0 || focused == nil {
			return
		}
		defer capture.release(focused)
		var id uint32
		matches = api.axWindowID(focused, &id) == 0 && id == w.id
	})
	return matches
}

// FrontmostWindow returns the frontmost capturable normal app window on the
// physical main display. It is used to make a new virtual desktop immediately
// usable instead of requiring the viewer to pick an app first.
func FrontmostWindow() (Window, error) {
	api, err := loadWindowInput()
	if err != nil {
		return Window{}, err
	}
	input, err := loadInput()
	if err != nil {
		return Window{}, err
	}
	capture, err := loadCapture()
	if err != nil {
		return Window{}, err
	}
	if api.copyInfo == nil {
		return Window{}, errors.New("window list is unavailable")
	}
	mainBounds := input.bounds(capture.mainDisplayID())
	if mainBounds.Width <= 1 || mainBounds.Height <= 1 {
		return Window{}, errors.New("main display bounds are unavailable")
	}
	var selected Window
	withPool(func() {
		const onScreenOnly = 1 << 0
		const excludeDesktopElements = 1 << 4
		list := api.copyInfo(onScreenOnly|excludeDesktopElements, 0)
		if list == 0 {
			return
		}
		defer releaseObject(list)
		count := objc.Send[uint64](list, objc.RegisterName("count"))
		dictValue := func(dict objc.ID, key string) objc.ID {
			name := objc.ID(objc.GetClass("NSString")).Send(
				objc.RegisterName("stringWithUTF8String:"), key,
			)
			return dict.Send(objc.RegisterName("objectForKey:"), name)
		}
		stringValue := func(dict objc.ID, key string) string {
			value := dictValue(dict, key)
			if value == 0 || !objc.Send[bool](value, objc.RegisterName("respondsToSelector:"), selUTF8String) {
				return ""
			}
			return objcString(value)
		}
		for i := uint64(0); i < count; i++ {
			info := list.Send(objc.RegisterName("objectAtIndex:"), i)
			if objc.Send[int32](dictValue(info, "kCGWindowLayer"), objc.RegisterName("intValue")) != 0 {
				continue
			}
			if objc.Send[float64](dictValue(info, "kCGWindowAlpha"), objc.RegisterName("doubleValue")) <= 0.01 {
				continue
			}
			frame := dictValue(info, "kCGWindowBounds")
			if frame == 0 {
				continue
			}
			number := func(key string) float64 {
				return objc.Send[float64](dictValue(frame, key), objc.RegisterName("doubleValue"))
			}
			x, y, w, h := number("X"), number("Y"), number("Width"), number("Height")
			if w <= 1 || h <= 1 {
				continue
			}
			cx, cy := x+w/2, y+h/2
			if cx < mainBounds.X || cx >= mainBounds.X+mainBounds.Width ||
				cy < mainBounds.Y || cy >= mainBounds.Y+mainBounds.Height {
				continue
			}
			id := objc.Send[uint32](dictValue(info, "kCGWindowNumber"), objc.RegisterName("unsignedIntValue"))
			if id == 0 {
				continue
			}
			title := stringValue(info, "kCGWindowName")
			owner := stringValue(info, "kCGWindowOwnerName")
			candidate := windowCandidate{ID: id, Title: title, Owner: owner, Width: int(w), Height: int(h)}
			if !capturableWindow(candidate) {
				continue
			}
			selected = Window{ID: id, Title: trimWindowLabel(title), Owner: trimWindowLabel(owner)}
			return
		}
	})
	if selected.ID == 0 {
		return Window{}, errors.New("no capturable app window is open on the main display")
	}
	return selected, nil
}

func (w *windowInput) post(api *inputAPI, event unsafe.Pointer, point *screenPoint, bounds cgRect) {
	if point != nil {
		// Route mouse events to the selected window without activating the app
		// or sending events to the physical desktop's HID event tap.
		const windowNumber, windowUnderPointer, windowCanHandleEvent = 51, 91, 92
		for _, field := range []uint32{windowNumber, windowUnderPointer, windowCanHandleEvent} {
			api.setInteger(event, field, int64(w.id))
		}
		const mouseEventSubtype, windowSubtype = 7, 3
		api.setInteger(event, mouseEventSubtype, windowSubtype)
		w.api.setLocation(event, point.X-bounds.X, point.Y-bounds.Y)
	}
	w.api.postToPID(w.pid, event)
}

type movedWindow struct {
	id          uint32
	pid         int32
	position    cgPoint
	size        cgSize
	hasPosition bool
	hasSize     bool
}

// showWindowOnDisplay moves the chosen app window onto the virtual display and
// brings the app forward, so selecting an app in the phone's virtual screen is
// a single tap rather than a desktop drag across displays.
func showWindowOnDisplay(windowID uint32, bounds cgRect) (*movedWindow, error) {
	if windowID == 0 {
		return nil, errors.New("invalid screen cast window")
	}
	api, err := loadWindowInput()
	if err != nil {
		return nil, err
	}
	if api.createAXApp == nil || api.copyAXValue == nil || api.axWindowID == nil ||
		api.setAXValue == nil || api.axAction == nil || api.axValueMake == nil {
		return nil, errors.New("Mac Accessibility API is unavailable")
	}
	capture, err := loadCapture()
	if err != nil {
		return nil, err
	}
	target := newWindowInput(windowID)
	if target == nil {
		return nil, errors.New("the selected window is no longer available")
	}

	var moveErr error
	record := &movedWindow{id: windowID, pid: target.pid}
	withPool(func() {
		attr := func(name string) objc.ID {
			return objc.ID(objc.GetClass("NSString")).Send(
				objc.RegisterName("stringWithUTF8String:"), name,
			)
		}
		app := api.createAXApp(target.pid)
		if app == nil {
			moveErr = errors.New("cannot access the selected application")
			return
		}
		defer capture.release(app)

		var raw unsafe.Pointer
		if api.copyAXValue(app, attr("AXWindows"), &raw) != 0 || raw == nil {
			moveErr = errors.New("the selected application has no accessible window")
			return
		}
		defer capture.release(raw)
		windows := *(*objc.ID)(unsafe.Pointer(&raw))
		count := objc.Send[uint64](windows, objc.RegisterName("count"))
		var window unsafe.Pointer
		for i := uint64(0); i < count; i++ {
			candidate := windows.Send(objc.RegisterName("objectAtIndex:"), i)
			var id uint32
			if api.axWindowID(objcPointer(candidate), &id) == 0 && id == windowID {
				window = objcPointer(candidate)
				break
			}
		}
		if window == nil {
			moveErr = errors.New("the selected window is no longer accessible")
			return
		}

		if api.axValueGet != nil {
			for _, item := range []struct {
				name string
				kind int32
				ptr  unsafe.Pointer
				ok   *bool
			}{
				{"AXPosition", 1, unsafe.Pointer(&record.position), &record.hasPosition},
				{"AXSize", 2, unsafe.Pointer(&record.size), &record.hasSize},
			} {
				var value unsafe.Pointer
				if api.copyAXValue(window, attr(item.name), &value) == 0 && value != nil {
					*item.ok = api.axValueGet(value, item.kind, item.ptr) != 0
					capture.release(value)
				}
			}
		}

		// Fill the phone-shaped display below the macOS menu bar. Most apps
		// accept AXSize; position is applied first so even fixed-size windows
		// land fully on the virtual display.
		const menuBarHeight = 28.0
		width := bounds.Width
		height := bounds.Height - menuBarHeight
		if height < 240 {
			height = bounds.Height
		}
		point := cgPoint{X: bounds.X, Y: bounds.Y + bounds.Height - height}
		size := cgSize{Width: width, Height: height}
		if position := api.axValueMake(1, unsafe.Pointer(&point)); position != nil {
			defer capture.release(position)
			if api.setAXValue(window, attr("AXPosition"), position) != 0 {
				moveErr = errors.New("the selected window cannot be moved")
				return
			}
		} else {
			moveErr = errors.New("cannot create window position")
			return
		}
		if dimensions := api.axValueMake(2, unsafe.Pointer(&size)); dimensions != nil {
			defer capture.release(dimensions)
			_ = api.setAXValue(window, attr("AXSize"), dimensions)
		}
		_ = api.axAction(window, attr("AXRaise"))
		running := objc.ID(objc.GetClass("NSRunningApplication")).Send(
			objc.RegisterName("runningApplicationWithProcessIdentifier:"), target.pid,
		)
		if running != 0 {
			// IgnoringOtherApps only; activating all windows would pull every
			// window of the app toward the user's desktop/display.
			running.Send(objc.RegisterName("activateWithOptions:"), uint64(2))
		}
	})
	if moveErr != nil {
		return nil, moveErr
	}
	return record, nil
}

// focusWindow brings the selected app to the front and makes its window key.
// The window lives on the secondary virtual display; without making it the
// focused window, routed keyboard events have no first responder.
func focusWindow(pid int32, windowID uint32) {
	if pid <= 0 || windowID == 0 {
		return
	}
	api, err := loadWindowInput()
	if err != nil || api.createAXApp == nil || api.copyAXValue == nil || api.axWindowID == nil {
		return
	}
	capture, captureErr := loadCapture()
	withPool(func() {
		running := objc.ID(objc.GetClass("NSRunningApplication")).Send(
			objc.RegisterName("runningApplicationWithProcessIdentifier:"), pid,
		)
		if running != 0 {
			running.Send(objc.RegisterName("activateWithOptions:"), uint64(2))
		}
		app := api.createAXApp(pid)
		if app == nil {
			return
		}
		if captureErr == nil {
			defer capture.release(app)
		}
		attr := func(name string) objc.ID {
			return objc.ID(objc.GetClass("NSString")).Send(
				objc.RegisterName("stringWithUTF8String:"), name,
			)
		}
		var raw unsafe.Pointer
		if api.copyAXValue(app, attr("AXWindows"), &raw) != 0 || raw == nil {
			return
		}
		if captureErr == nil {
			defer capture.release(raw)
		}
		windows := *(*objc.ID)(unsafe.Pointer(&raw))
		count := objc.Send[uint64](windows, objc.RegisterName("count"))
		for i := uint64(0); i < count; i++ {
			candidate := windows.Send(objc.RegisterName("objectAtIndex:"), i)
			var id uint32
			if api.axWindowID(objcPointer(candidate), &id) == 0 && id == windowID {
				window := objcPointer(candidate)
				_ = api.setAXValue(app, attr("AXFocusedWindow"), window)
				_ = api.axAction(window, attr("AXRaise"))
				return
			}
		}
	})
}

// windowAtPoint returns the frontmost normal window containing socketPoint.
// The virtual display is usually a secondary display; synthetic HID clicks at
// its coordinates are ignored by WindowServer there, so pointer events are
// routed straight to the window under the pointer instead.
func windowAtPoint(screenPoint cgPoint) (uint32, bool) {
	api, err := loadWindowInput()
	if err != nil {
		return 0, false
	}
	var id uint32
	withPool(func() {
		const onScreenOnly = 1 << 0
		const excludeDesktopElements = 1 << 4
		list := api.copyInfo(onScreenOnly|excludeDesktopElements, 0)
		if list == 0 {
			return
		}
		defer releaseObject(list)
		count := objc.Send[uint64](list, objc.RegisterName("count"))
		value := func(dict objc.ID, key string) objc.ID {
			name := objc.ID(objc.GetClass("NSString")).Send(
				objc.RegisterName("stringWithUTF8String:"), key,
			)
			return dict.Send(objc.RegisterName("objectForKey:"), name)
		}
		for i := uint64(0); i < count; i++ {
			info := list.Send(objc.RegisterName("objectAtIndex:"), i)
			if objc.Send[int32](value(info, "kCGWindowLayer"), objc.RegisterName("intValue")) != 0 {
				continue
			}
			if objc.Send[float64](value(info, "kCGWindowAlpha"), objc.RegisterName("doubleValue")) <= 0.01 {
				continue
			}
			frame := value(info, "kCGWindowBounds")
			number := func(key string) float64 {
				return objc.Send[float64](value(frame, key), objc.RegisterName("doubleValue"))
			}
			x, y := number("X"), number("Y")
			w, h := number("Width"), number("Height")
			if w <= 1 || h <= 1 {
				continue
			}
			if screenPoint.X < x || screenPoint.X >= x+w || screenPoint.Y < y || screenPoint.Y >= y+h {
				continue
			}
			candidate := objc.Send[uint32](value(info, "kCGWindowNumber"), objc.RegisterName("unsignedIntValue"))
			if candidate != 0 {
				id = candidate
				return
			}
		}
	})
	return id, id != 0
}

// windowForPIDOnDisplay returns the frontmost normal window owned by pid whose
// center lies on display. It is used after opening an app to find the window
// macOS created on the main display before moving it to the virtual display.
func windowForPIDOnDisplay(pid int32, display cgRect) (uint32, bool) {
	if pid <= 0 || display.Width <= 1 || display.Height <= 1 {
		return 0, false
	}
	api, err := loadWindowInput()
	if err != nil {
		return 0, false
	}
	var id uint32
	withPool(func() {
		const onScreenOnly = 1 << 0
		const excludeDesktopElements = 1 << 4
		list := api.copyInfo(onScreenOnly|excludeDesktopElements, 0)
		if list == 0 {
			return
		}
		defer releaseObject(list)
		count := objc.Send[uint64](list, objc.RegisterName("count"))
		value := func(dict objc.ID, key string) objc.ID {
			return dict.Send(objc.RegisterName("objectForKey:"), nsString(key))
		}
		for i := uint64(0); i < count; i++ {
			info := list.Send(objc.RegisterName("objectAtIndex:"), i)
			if objc.Send[int32](value(info, "kCGWindowLayer"), objc.RegisterName("intValue")) != 0 {
				continue
			}
			if objc.Send[float64](value(info, "kCGWindowAlpha"), objc.RegisterName("doubleValue")) <= 0.01 {
				continue
			}
			if objc.Send[int32](value(info, "kCGWindowOwnerPID"), objc.RegisterName("intValue")) != pid {
				continue
			}
			frame := value(info, "kCGWindowBounds")
			number := func(key string) float64 {
				return objc.Send[float64](value(frame, key), objc.RegisterName("doubleValue"))
			}
			x, y, w, h := number("X"), number("Y"), number("Width"), number("Height")
			if w < 160 || h < 90 {
				continue
			}
			cx, cy := x+w/2, y+h/2
			if cx < display.X || cx >= display.X+display.Width ||
				cy < display.Y || cy >= display.Y+display.Height {
				continue
			}
			candidate := objc.Send[uint32](value(info, "kCGWindowNumber"), objc.RegisterName("unsignedIntValue"))
			if candidate != 0 {
				id = candidate
				return
			}
		}
	})
	return id, id != 0
}

// restoreMovedWindow puts a previously selected app window back on the
// physical desktop with its original frame, so switching apps in the phone's
// picker leaves only the newly selected window on the virtual display.
func restoreMovedWindow(record movedWindow) error {
	if record.id == 0 || (!record.hasPosition && !record.hasSize) {
		return nil
	}
	api, err := loadWindowInput()
	if err != nil {
		return err
	}
	capture, err := loadCapture()
	if err != nil {
		return err
	}
	target := newWindowInput(record.id)
	if target == nil {
		return nil
	}
	withPool(func() {
		attr := func(name string) objc.ID {
			return objc.ID(objc.GetClass("NSString")).Send(
				objc.RegisterName("stringWithUTF8String:"), name,
			)
		}
		app := api.createAXApp(target.pid)
		if app == nil {
			return
		}
		defer capture.release(app)
		var raw unsafe.Pointer
		if api.copyAXValue(app, attr("AXWindows"), &raw) != 0 || raw == nil {
			return
		}
		defer capture.release(raw)
		windows := *(*objc.ID)(unsafe.Pointer(&raw))
		count := objc.Send[uint64](windows, objc.RegisterName("count"))
		var window unsafe.Pointer
		for i := uint64(0); i < count; i++ {
			candidate := windows.Send(objc.RegisterName("objectAtIndex:"), i)
			var id uint32
			if api.axWindowID(objcPointer(candidate), &id) == 0 && id == record.id {
				window = objcPointer(candidate)
				break
			}
		}
		if window == nil {
			return
		}
		if record.hasSize {
			if value := api.axValueMake(2, unsafe.Pointer(&record.size)); value != nil {
				_ = api.setAXValue(window, attr("AXSize"), value)
				capture.release(value)
			}
		}
		if record.hasPosition {
			if value := api.axValueMake(1, unsafe.Pointer(&record.position)); value != nil {
				_ = api.setAXValue(window, attr("AXPosition"), value)
				capture.release(value)
			}
		}
	})
	return nil
}
