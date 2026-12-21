//go:build darwin

package screencast

import (
	"context"
	"errors"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/egoist/mygo/plugins/permissionflow"
)

type screenPoint struct{ X, Y float64 }

type inputAPI struct {
	bounds     func(uint32) cgRect
	mouse      func(unsafe.Pointer, uint32, screenPoint, uint32) unsafe.Pointer
	scroll     func(unsafe.Pointer, uint32, uint32, int32, int32, int32) unsafe.Pointer
	keyboard   func(unsafe.Pointer, uint16, bool) unsafe.Pointer
	setText    func(unsafe.Pointer, int, *uint16)
	setFlags   func(unsafe.Pointer, uint64)
	setPoint   func(unsafe.Pointer, screenPoint)
	setInteger func(unsafe.Pointer, uint32, int64)
	post       func(uint32, unsafe.Pointer)
	source     func(uint32) unsafe.Pointer
	warp       func(screenPoint) int32
}

var loadInput = sync.OnceValues(func() (*inputAPI, error) {
	api := new(inputAPI)
	handle, err := openFramework(frameworkCoreGraphics)
	if err != nil {
		return nil, err
	}
	for _, binding := range []struct {
		name   string
		target any
	}{
		{"CGDisplayBounds", &api.bounds},
		{"CGEventCreateMouseEvent", &api.mouse},
		{"CGEventCreateScrollWheelEvent2", &api.scroll},
		{"CGEventCreateKeyboardEvent", &api.keyboard},
		{"CGEventKeyboardSetUnicodeString", &api.setText},
		{"CGEventSetFlags", &api.setFlags},
		{"CGEventSetLocation", &api.setPoint},
		{"CGEventSetIntegerValueField", &api.setInteger},
		{"CGEventPost", &api.post},
		{"CGEventSourceCreate", &api.source},
		{"CGWarpMouseCursorPosition", &api.warp},
	} {
		if err := bindFunc(handle, binding.name, binding.target); err != nil {
			return nil, err
		}
	}
	return api, nil
})

func CanControl() bool {
	return permissionflow.Allowed(permissionflow.Accessibility)
}

func RequestControl() bool {
	st, _ := permissionflow.Request(context.Background(), permissionflow.Accessibility)
	return st == permissionflow.Granted
}

// NewController scopes pointer state and drag cleanup to one viewing session.
func NewController(windowID uint32) Controller {
	return newController(windowID, 0)
}

// NewDisplayController scopes pointer state and drag cleanup to one display.
func NewDisplayController(displayID uint32) Controller {
	return newController(0, displayID)
}

func newController(windowID, displayID uint32) Controller {
	if !CanControl() {
		return nil
	}
	api, _ := loadInput()
	capture, err := loadCapture()
	if err != nil {
		return nil
	}
	display := displayID
	if display == 0 {
		display = capture.mainDisplayID()
	}
	controller := &screenController{api: api, capture: capture, display: display}
	if api.source != nil {
		// Real HID-state events are accepted by all apps, including apps that
		// reject synthetic clicks created with a null event source.
		controller.source = api.source(1) // kCGEventSourceStateHIDSystemState
	}
	if windowID != 0 {
		controller.window = newWindowInput(windowID)
		if controller.window == nil {
			return nil
		}
	}
	return controller
}

type screenController struct {
	api          *inputAPI
	capture      *captureAPI
	display      uint32
	window       *windowInput
	bounds       cgRect
	pressed      bool
	last         screenPoint
	source       unsafe.Pointer
	moved        *movedWindow
	targetWindow *windowInput
}

func (c *screenController) KeyboardAvailable() bool {
	return c.window == nil || c.window.acceptsKeys()
}

func (c *screenController) Close() {
	if c.pressed {
		if c.window == nil || c.window.currentBounds() != (cgRect{}) {
			_ = c.mouse(2, 0, c.last, 1)
		}
		c.pressed = false
	}
	c.targetWindow = nil
	if c.moved != nil {
		_ = restoreMovedWindow(*c.moved)
		c.moved = nil
	}
	if c.source != nil {
		c.capture.release(c.source)
		c.source = nil
	}
}

func (c *screenController) Send(input Input) error {
	if err := input.validate(); err != nil {
		return err
	}
	if !CanControl() {
		return errors.New("Mac GUI requires Accessibility permission")
	}
	bounds := c.api.bounds(c.display)
	if c.window != nil {
		bounds = c.window.currentBounds()
		if (input.Action == "text" || input.Action == "key") && !c.window.acceptsKeys() {
			return errors.New("the selected window is not its application's key window")
		}
	}
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return errors.New("screen cast source is unavailable")
	}
	c.bounds = bounds
	if input.Action == "show_window" {
		if c.window != nil {
			return errors.New("choosing an app requires a virtual display")
		}
		if c.moved != nil && c.moved.id == input.WindowID {
			_, err := showWindowOnDisplay(input.WindowID, bounds)
			return err
		}
		if c.moved != nil {
			_ = restoreMovedWindow(*c.moved)
			c.moved = nil
		}
		record, err := showWindowOnDisplay(input.WindowID, bounds)
		if err == nil {
			c.moved = record
		}
		return err
	}
	if input.Action == "open_app" {
		return c.openApp(input.BundleID)
	}
	switch input.Action {
	case "key":
		key, _ := input.resolvedKey()
		return c.key(key, nil)
	case "text":
		// Small Unicode batches preserve Chinese input while respecting
		// CoreGraphics' 20 UTF-16 code unit limit per event.
		units := utf16.Encode([]rune(input.Text))
		for len(units) != 0 {
			count := min(20, len(units))
			if count < len(units) && units[count-1] >= 0xD800 && units[count-1] <= 0xDBFF {
				count--
			}
			if err := c.key(keyEvent{}, units[:count]); err != nil {
				return err
			}
			units = units[count:]
		}
		return nil
	}
	point := screenPoint{
		X: bounds.X + input.X*(bounds.Width-1),
		Y: bounds.Y + input.Y*(bounds.Height-1),
	}
	switch input.Action {
	case "move":
		return c.mouse(5, 0, point, 0)
	case "down":
		target := c.routedWindow(point)
		if err := c.mouseTo(target, 1, 0, point, 1); err != nil {
			return err
		}
		c.targetWindow = target
		c.pressed, c.last = true, point
	case "drag":
		if c.pressed {
			c.last = point
			return c.mouseTo(c.targetWindow, 6, 0, point, 1)
		}
	case "up":
		if c.pressed {
			target := c.targetWindow
			if target == nil {
				target = c.routedWindow(point)
			}
			if err := c.mouseTo(target, 2, 0, point, 1); err != nil {
				return err
			}
			c.pressed = false
			c.targetWindow = nil
		}
	case "click", "click2", "double", "right":
		down, up, button := uint32(1), uint32(2), uint32(0)
		if input.Action == "right" {
			down, up, button = 3, 4, 1
		}
		if input.Action == "click2" {
			// Second press of a double click: the phone already sent the
			// first press with clickState=1 so non-clickable gaps stay
			// responsive, and this press carries clickState=2.
			return c.click(down, up, button, point, 2)
		}
		clicks := int64(1)
		if input.Action == "double" {
			clicks = 2
		}
		for count := int64(1); count <= clicks; count++ {
			if err := c.click(down, up, button, point, count); err != nil {
				return err
			}
		}
	case "scroll":
		event := c.api.scroll(c.source, 0, 2, int32(input.DY), int32(input.DX), 0)
		if event == nil {
			return errors.New("cannot create macOS scroll event")
		}
		c.api.setPoint(event, point)
		if target := c.routedWindow(point); target != nil {
			bounds := target.currentBounds()
			if bounds.Width > 1 && bounds.Height > 1 {
				target.post(c.api, event, &point, bounds)
				c.capture.release(event)
				return nil
			}
		}
		c.post(event, &point)
	}
	return nil
}

func (c *screenController) click(down, up, button uint32, location screenPoint, clicks int64) error {
	// Position the real cursor first and give WindowServer a beat to route the
	// next press through the window under it. Posting press/release back to
	// back at a stale cursor location is ignored by browser/web views.
	if c.api.warp != nil {
		_ = c.api.warp(location)
	}
	target := c.routedWindow(location)
	if target == nil {
		if err := c.mouse(5, 0, location, 0); err != nil {
			return err
		}
	}
	time.Sleep(8 * time.Millisecond)
	if err := c.mouseTo(target, down, button, location, clicks); err != nil {
		return err
	}
	time.Sleep(14 * time.Millisecond)
	return c.mouseTo(target, up, button, location, clicks)
}

func (c *screenController) routedWindow(location screenPoint) *windowInput {
	if c.window != nil {
		return c.window
	}
	if c.capture != nil && c.display == c.capture.mainDisplayID() {
		return nil
	}
	id, ok := windowAtPoint(cgPoint{X: location.X, Y: location.Y})
	if !ok {
		return nil
	}
	if c.targetWindow != nil && c.targetWindow.id == id {
		return c.targetWindow
	}
	// Also try the window under a cached route before replacing it.
	c.targetWindow = newWindowInput(id)
	if c.targetWindow != nil {
		focusWindow(c.targetWindow.pid, c.targetWindow.id)
	}
	return c.targetWindow
}

func (c *screenController) mouse(kind, button uint32, location screenPoint, clicks int64) error {
	return c.mouseTo(nil, kind, button, location, clicks)
}

func (c *screenController) mouseTo(target *windowInput, kind, button uint32, location screenPoint, clicks int64) error {
	event := c.api.mouse(c.source, kind, location, button)
	if event == nil {
		return errors.New("cannot create macOS pointer event")
	}
	if clicks != 0 {
		c.api.setInteger(event, 1, clicks)
	}
	if target != nil {
		bounds := target.currentBounds()
		if bounds.Width > 1 && bounds.Height > 1 {
			target.post(c.api, event, &location, bounds)
			c.capture.release(event)
			return nil
		}
	}
	c.post(event, &location)
	return nil
}

func (c *screenController) keyboardTarget() *windowInput {
	if c.window != nil {
		return c.window
	}
	if c.capture == nil || c.display == c.capture.mainDisplayID() {
		return nil
	}
	if c.targetWindow != nil {
		if bounds := c.targetWindow.currentBounds(); bounds.Width > 1 && bounds.Height > 1 {
			return c.targetWindow
		}
		c.targetWindow = nil
	}
	bounds := c.api.bounds(c.display)
	if bounds.Width <= 1 || bounds.Height <= 1 {
		return nil
	}
	id, ok := windowAtPoint(cgPoint{
		X: bounds.X + bounds.Width/2,
		Y: bounds.Y + bounds.Height/2,
	})
	if !ok {
		return nil
	}
	c.targetWindow = newWindowInput(id)
	if c.targetWindow != nil {
		focusWindow(c.targetWindow.pid, c.targetWindow.id)
	}
	return c.targetWindow
}

func (c *screenController) key(key keyEvent, text []uint16) error {
	target := c.keyboardTarget()
	for _, down := range []bool{true, false} {
		event := c.api.keyboard(c.source, key.code, down)
		if event == nil {
			return errors.New("cannot create macOS keyboard event")
		}
		if len(text) != 0 {
			c.api.setText(event, len(text), &text[0])
		}
		c.api.setFlags(event, key.flags)
		if target != nil {
			target.post(c.api, event, nil, cgRect{})
			c.capture.release(event)
		} else {
			c.post(event, nil)
		}
	}
	return nil
}

func (c *screenController) post(event unsafe.Pointer, point *screenPoint) {
	if c.window != nil {
		c.window.post(c.api, event, point, c.bounds)
	} else {
		c.api.post(0, event) // kCGHIDEventTap
	}
	c.capture.release(event)
}
