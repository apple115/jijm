//go:build darwin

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

// showWindowOnDisplay moves the chosen app window onto the virtual display and
// brings the app forward, so selecting an app in the phone's virtual screen is
// a single tap rather than a desktop drag across displays.
func showWindowOnDisplay(windowID uint32, bounds cgRect) error {
	if windowID == 0 {
		return errors.New("invalid screen cast window")
	}
	api, err := loadWindowInput()
	if err != nil {
		return err
	}
	if api.createAXApp == nil || api.copyAXValue == nil || api.axWindowID == nil ||
		api.setAXValue == nil || api.axAction == nil || api.axValueMake == nil {
		return errors.New("Mac Accessibility API is unavailable")
	}
	capture, err := loadCapture()
	if err != nil {
		return err
	}
	target := newWindowInput(windowID)
	if target == nil {
		return errors.New("the selected window is no longer available")
	}

	var moveErr error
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
			running.Send(objc.RegisterName("activateWithOptions:"), uint64(3))
		}
	})
	return moveErr
}
