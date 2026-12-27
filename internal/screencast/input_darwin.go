//go:build darwin && !ios

package screencast

import (
	"errors"
	"jijm/internal/model"
	"math"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"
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
	} {
		if err := bindFunc(handle, binding.name, binding.target); err != nil {
			return nil, err
		}
	}
	return api, nil
})

func CanControl() bool {
	return accessibilityAllowed()
}

func RequestControl() bool {
	return requestAccessibilityAccess()
}

func NewController(windowID uint32) Controller {
	return newController(windowID, 0)
}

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

		controller.source = api.source(1)
	}
	if windowID != 0 {
		controller.window = newWindowInput(windowID)
		if controller.window == nil {
			return nil
		}
	}
	return controller
}

const (
	controlCheckCacheTTL = 2 * time.Second
	boundsCacheTTL       = 500 * time.Millisecond
	windowBoundsCacheTTL = 250 * time.Millisecond
	multiClickWindow     = 500 * time.Millisecond
	multiClickMaxDist    = 4.0
	windowFocusSettle    = 30 * time.Millisecond
)

type clickTracker struct {
	lastAt     time.Time
	lastPos    screenPoint
	lastButton uint32
	count      int64
}

func (t *clickTracker) next(button uint32, pos screenPoint, now time.Time) int64 {
	if !t.lastAt.IsZero() &&
		t.lastButton == button &&
		now.Sub(t.lastAt) <= multiClickWindow &&
		math.Hypot(pos.X-t.lastPos.X, pos.Y-t.lastPos.Y) <= multiClickMaxDist {
		t.count++
		if t.count > 3 {
			t.count = 1
		}
	} else {
		t.count = 1
	}
	t.lastAt = now
	t.lastPos = pos
	t.lastButton = button
	return t.count
}

type screenController struct {
	api          *inputAPI
	capture      *captureAPI
	display      uint32
	window       *windowInput
	bounds       cgRect
	boundsAt     time.Time
	controlOK    bool
	controlAt    time.Time
	pressed      bool
	last         screenPoint
	source       unsafe.Pointer
	moved        *movedWindow
	targetWindow *windowInput
	targetBounds cgRect
	targetAt     time.Time
	scrollWindow *windowInput
	scrollBounds cgRect
	scrollPos    screenPoint
	scrollAt     time.Time
	clicks       clickTracker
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

func (c *screenController) canControlCached(now time.Time) bool {
	if !c.controlAt.IsZero() && now.Sub(c.controlAt) < controlCheckCacheTTL {
		return c.controlOK
	}
	c.controlOK = CanControl()
	c.controlAt = now
	return c.controlOK
}

func (c *screenController) displayBoundsCached(now time.Time) cgRect {
	if c.window == nil && !c.boundsAt.IsZero() && now.Sub(c.boundsAt) < boundsCacheTTL &&
		c.bounds.Width > 0 && c.bounds.Height > 0 {
		return c.bounds
	}
	bounds := c.api.bounds(c.display)
	if c.window != nil {
		bounds = c.window.currentBounds()
	}
	c.bounds = bounds
	c.boundsAt = now
	return bounds
}

func (c *screenController) releaseIfPressed() {
	if !c.pressed {
		return
	}
	target := c.targetWindow
	if target != nil && c.targetBounds.Width > 1 && c.targetBounds.Height > 1 {
		_ = c.mouseToWithBounds(target, c.targetBounds, 2, 0, c.last, 1)
	} else {
		_ = c.mouse(2, 0, c.last, 1)
	}
	c.pressed = false
	c.targetWindow = nil
	c.targetBounds = cgRect{}
}

func (c *screenController) Send(input Input) error {
	if err := input.Validate(); err != nil {
		return err
	}
	now := time.Now()
	if !c.canControlCached(now) {
		return errors.New("Mac GUI requires Accessibility permission")
	}
	bounds := c.displayBoundsCached(now)
	if c.window != nil && (input.Action == "text" || input.Action == "key") && !c.window.acceptsKeys() {
		return errors.New("the selected window is not its application's key window")
	}
	if bounds.Width <= 0 || bounds.Height <= 0 {
		c.boundsAt = time.Time{}
		return errors.New("screen cast source is unavailable")
	}
	if input.Action == "show_window" {
		if c.window != nil {
			return errors.New("choosing an app requires a virtual display")
		}
		c.targetWindow = nil
		c.targetBounds = cgRect{}
		c.scrollWindow = nil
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
		c.targetWindow = nil
		c.targetBounds = cgRect{}
		c.scrollWindow = nil
		return c.openApp(input.BundleID)
	}
	switch input.Action {
	case "key":
		key, _ := input.ResolvedKey()
		return c.key(key, nil)
	case "text":

		units := utf16.Encode([]rune(input.Text))
		for len(units) != 0 {
			count := min(20, len(units))
			if count < len(units) && units[count-1] >= 0xD800 && units[count-1] <= 0xDBFF {
				count--
			}
			if err := c.key(model.KeyEvent{}, units[:count]); err != nil {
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
		c.releaseIfPressed()
		target, focusedNew := c.routedWindow(point)
		if focusedNew {
			time.Sleep(windowFocusSettle)
		}
		var targetBounds cgRect
		if target != nil {
			targetBounds = target.currentBounds()
		}
		if err := c.mouseToWithBounds(target, targetBounds, 1, 0, point, 1); err != nil {
			return err
		}
		c.targetWindow = target
		c.targetBounds = targetBounds
		c.targetAt = now
		c.pressed, c.last = true, point
	case "drag":
		if c.pressed {
			c.last = point
			targetBounds := c.targetBounds
			if c.targetWindow != nil && (targetBounds.Width <= 1 || now.Sub(c.targetAt) >= windowBoundsCacheTTL) {
				targetBounds = c.targetWindow.currentBounds()
				c.targetBounds = targetBounds
				c.targetAt = now
			}
			return c.mouseToWithBounds(c.targetWindow, targetBounds, 6, 0, point, 1)
		}
	case "up":
		if c.pressed {
			target := c.targetWindow
			targetBounds := c.targetBounds
			if target == nil {
				target, _ = c.routedWindow(point)
				if target != nil {
					targetBounds = target.currentBounds()
				}
			}
			if err := c.mouseToWithBounds(target, targetBounds, 2, 0, point, 1); err != nil {
				return err
			}
			c.pressed = false
			c.targetWindow = nil
			c.targetBounds = cgRect{}
		}
	case "click", "click2", "double", "right":
		c.releaseIfPressed()
		down, up, button := uint32(1), uint32(2), uint32(0)
		if input.Action == "right" {
			down, up, button = 3, 4, 1
		}
		if input.Action == "click2" {
			return c.click(down, up, button, point, 2)
		}
		if input.Action == "double" {
			for count := int64(1); count <= 2; count++ {
				if err := c.click(down, up, button, point, count); err != nil {
					return err
				}
			}
			return nil
		}
		clicks := c.clicks.next(button, point, now)
		return c.click(down, up, button, point, clicks)
	case "scroll":
		event := c.api.scroll(c.source, 0, 2, int32(input.DY), int32(input.DX), 0)
		if event == nil {
			return errors.New("cannot create macOS scroll event")
		}
		c.api.setPoint(event, point)
		target, targetBounds := c.scrollTarget(point, now)
		if target != nil && targetBounds.Width > 1 && targetBounds.Height > 1 {
			target.post(c.api, event, &point, targetBounds)
			c.capture.release(event)
			return nil
		}
		c.post(event, &point)
	}
	return nil
}

func (c *screenController) scrollTarget(point screenPoint, now time.Time) (*windowInput, cgRect) {
	if c.scrollWindow != nil &&
		now.Sub(c.scrollAt) < windowBoundsCacheTTL &&
		math.Hypot(point.X-c.scrollPos.X, point.Y-c.scrollPos.Y) <= 8 &&
		c.scrollBounds.Width > 1 && c.scrollBounds.Height > 1 {
		return c.scrollWindow, c.scrollBounds
	}
	target, _ := c.routedWindow(point)
	if target == nil {
		c.scrollWindow = nil
		c.scrollBounds = cgRect{}
		return nil, cgRect{}
	}
	bounds := target.currentBounds()
	c.scrollWindow = target
	c.scrollBounds = bounds
	c.scrollPos = point
	c.scrollAt = now
	return target, bounds
}

func (c *screenController) click(down, up, button uint32, location screenPoint, clicks int64) error {
	target, focusedNew := c.routedWindow(location)
	if focusedNew {
		time.Sleep(windowFocusSettle)
	}
	var targetBounds cgRect
	if target != nil {
		targetBounds = target.currentBounds()
	} else {
		if err := c.mouse(5, 0, location, 0); err != nil {
			return err
		}
	}
	if err := c.mouseToWithBounds(target, targetBounds, down, button, location, clicks); err != nil {
		return err
	}
	time.Sleep(4 * time.Millisecond)
	return c.mouseToWithBounds(target, targetBounds, up, button, location, clicks)
}

func (c *screenController) routedWindow(location screenPoint) (*windowInput, bool) {
	if c.window != nil {
		return c.window, false
	}
	if c.capture != nil && c.display == c.capture.mainDisplayID() {
		return nil, false
	}
	id, ok := windowAtPoint(cgPoint{X: location.X, Y: location.Y})
	if !ok {
		return nil, false
	}
	if c.targetWindow != nil && c.targetWindow.id == id {
		return c.targetWindow, false
	}

	c.targetWindow = newWindowInput(id)
	if c.targetWindow != nil {
		focusWindow(c.targetWindow.pid, c.targetWindow.id)
		return c.targetWindow, true
	}
	return nil, false
}

func (c *screenController) mouse(kind, button uint32, location screenPoint, clicks int64) error {
	return c.mouseToWithBounds(nil, cgRect{}, kind, button, location, clicks)
}

func (c *screenController) mouseToWithBounds(target *windowInput, bounds cgRect, kind, button uint32, location screenPoint, clicks int64) error {
	event := c.api.mouse(c.source, kind, location, button)
	if event == nil {
		return errors.New("cannot create macOS pointer event")
	}
	if clicks != 0 {
		c.api.setInteger(event, 1, clicks)
	}
	if target != nil && bounds.Width > 1 && bounds.Height > 1 {
		target.post(c.api, event, &location, bounds)
		c.capture.release(event)
		return nil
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

func (c *screenController) key(key model.KeyEvent, text []uint16) error {
	target := c.keyboardTarget()
	for _, down := range []bool{true, false} {
		event := c.api.keyboard(c.source, key.Code, down)
		if event == nil {
			return errors.New("cannot create macOS keyboard event")
		}
		if len(text) != 0 {
			c.api.setText(event, len(text), &text[0])
		}
		c.api.setFlags(event, key.Flags)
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
		c.api.post(0, event)
	}
	c.capture.release(event)
}
