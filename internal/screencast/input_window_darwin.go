//go:build darwin

package screencast

import (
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
