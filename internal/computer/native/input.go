//go:build darwin

package native

import (
	"errors"
	"fmt"
	"time"
)

const (
	typeKeyDelay = 12 * time.Millisecond
	clickDownGap = 20 * time.Millisecond
	clickPairGap = 60 * time.Millisecond
)

// associateMouse stamps a synthesized mouse event with the target window.
// Chromium drops background mouse events that lack these fields.
func associateMouse(cg *cgAPI, event uintptr, windowID uint32, localX, localY float64, subtype bool) {
	cg.eventSetIntegerValueField(event, fieldWindowNumber, int64(windowID))
	cg.eventSetIntegerValueField(event, fieldWindowUnderPointer, int64(windowID))
	cg.eventSetIntegerValueField(event, fieldWindowCanHandleEvent, int64(windowID))
	if subtype {
		cg.eventSetIntegerValueField(event, fieldMouseEventSubtype, mouseEventSubtypeWindow)
	}
	if cg.eventSetWindowLocation != nil {
		cg.eventSetWindowLocation(event, localX, localY)
	}
}

func (b *backend) Click(windowID uint32, x, y float64, button string, clicks int) error {
	window, err := b.lookupWindow(windowID)
	if err != nil {
		return err
	}
	binding, err := mouseBindingFor(button)
	if err != nil {
		return err
	}
	if clicks < 1 {
		clicks = 1
	}
	cg, err := coreGraphics()
	if err != nil {
		return err
	}
	cf, err := coreFoundation()
	if err != nil {
		return err
	}
	gx, gy, lx, ly := windowPoint(window, x, y)

	if binding.primer {
		postActivationPrimer(cg, cf, window)
	}
	for click := 1; click <= clicks; click++ {
		event := cg.eventCreateMouse(0, binding.down, gx, gy, binding.button)
		if event == 0 {
			return errors.New("CGEventCreateMouseEvent failed")
		}
		cg.eventSetIntegerValueField(event, fieldMouseEventButton, int64(binding.button))
		cg.eventSetIntegerValueField(event, fieldMouseEventClickState, int64(click))
		associateMouse(cg, event, window.ID, lx, ly, true)
		cg.eventPostToPid(window.PID, event)
		cf.release(event)

		time.Sleep(clickDownGap)

		event = cg.eventCreateMouse(0, binding.up, gx, gy, binding.button)
		if event == 0 {
			return errors.New("CGEventCreateMouseEvent failed")
		}
		cg.eventSetIntegerValueField(event, fieldMouseEventButton, int64(binding.button))
		cg.eventSetIntegerValueField(event, fieldMouseEventClickState, int64(click))
		associateMouse(cg, event, window.ID, lx, ly, true)
		cg.eventPostToPid(window.PID, event)
		cf.release(event)

		if click < clicks {
			time.Sleep(clickPairGap)
		}
	}
	return nil
}

// postActivationPrimer sends the off-screen (-1,-1) click pair Chromium
// requires before it treats a synthetic click as user activation.
func postActivationPrimer(cg *cgAPI, cf *cfAPI, window Window) {
	for _, eventType := range []uint32{eventLeftMouseDown, eventLeftMouseUp} {
		event := cg.eventCreateMouse(0, eventType, -1, -1, 0)
		if event == 0 {
			continue
		}
		cg.eventSetIntegerValueField(event, fieldMouseEventButton, 0)
		cg.eventSetIntegerValueField(event, fieldMouseEventClickState, 1)
		associateMouse(cg, event, window.ID, -1, -1, true)
		cg.eventPostToPid(window.PID, event)
		cf.release(event)
	}
}

func (b *backend) Scroll(windowID uint32, x, y, dx, dy float64) error {
	window, err := b.lookupWindow(windowID)
	if err != nil {
		return err
	}
	cg, err := coreGraphics()
	if err != nil {
		return err
	}
	cf, err := coreFoundation()
	if err != nil {
		return err
	}
	gx, gy, lx, ly := windowPoint(window, x, y)
	wheelX, wheelY := scrollDeltas(dx, dy)
	event := cg.eventCreateScrollWheel(0, scrollEventUnitPixel, 2, wheelY, wheelX, 0)
	if event == 0 {
		return errors.New("CGEventCreateScrollWheelEvent2 failed")
	}
	defer cf.release(event)
	// The synthesized scroll event starts at (0,0). Without an explicit
	// location and window association Chromium has nothing to scroll.
	cg.eventSetLocation(event, gx, gy)
	associateMouse(cg, event, window.ID, lx, ly, false)
	cg.eventPostToPid(window.PID, event)
	return nil
}

func (b *backend) Type(windowID uint32, text string, enter bool) error {
	window, err := b.lookupWindow(windowID)
	if err != nil {
		return err
	}
	cg, err := coreGraphics()
	if err != nil {
		return err
	}
	cf, err := coreFoundation()
	if err != nil {
		return err
	}
	if enter {
		text += "\n"
	}
	for _, r := range text {
		stroke := keyStrokeFor(r)
		var flags uint64
		if stroke.shift {
			flags = flagShift
		}
		if err := postKeyEvent(cg, cf, window, stroke.code, flags, utf16Payload(string(r))); err != nil {
			return err
		}
		time.Sleep(typeKeyDelay)
	}
	return nil
}

func (b *backend) Key(windowID uint32, keyCode int, mods []string, text string) error {
	if keyCode < 0 || keyCode > 0xFFFF {
		return fmt.Errorf("key code %d out of range", keyCode)
	}
	window, err := b.lookupWindow(windowID)
	if err != nil {
		return err
	}
	cg, err := coreGraphics()
	if err != nil {
		return err
	}
	cf, err := coreFoundation()
	if err != nil {
		return err
	}
	var payload []uint16
	if text != "" {
		payload = utf16Payload(text)
	}
	return postKeyEvent(cg, cf, window, uint16(keyCode), modifierMask(mods), payload)
}

// postKeyEvent posts a key down/up pair to the window's process. Synthetic
// cross-process keys only produce text when they carry an explicit Unicode
// payload; the system does not translate virtual keycodes for them.
func postKeyEvent(cg *cgAPI, cf *cfAPI, window Window, keyCode uint16, flags uint64, payload []uint16) error {
	down := cg.eventCreateKeyboard(0, keyCode, true)
	if down == 0 {
		return errors.New("CGEventCreateKeyboardEvent failed")
	}
	up := cg.eventCreateKeyboard(0, keyCode, false)
	if up == 0 {
		cf.release(down)
		return errors.New("CGEventCreateKeyboardEvent failed")
	}
	defer cf.release(down)
	defer cf.release(up)

	for _, event := range []uintptr{down, up} {
		cg.eventSetFlags(event, flags)
		cg.eventSetIntegerValueField(event, fieldWindowNumber, int64(window.ID))
		if len(payload) > 0 {
			cg.eventKeyboardSetUnicode(event, uint64(len(payload)), &payload[0])
		}
		cg.eventPostToPid(window.PID, event)
	}
	return nil
}
