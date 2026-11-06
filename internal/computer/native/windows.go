//go:build darwin

package native

import (
	"errors"
	"fmt"
	"unsafe"
)

const (
	kCGWindowListOptionIncludingWindow = 1 << 3

	keyWindowNumber   = "kCGWindowNumber"
	keyWindowOwnerPID = "kCGWindowOwnerPID"
	keyWindowOwner    = "kCGWindowOwnerName"
	keyWindowName     = "kCGWindowName"
	keyWindowBounds   = "kCGWindowBounds"
	keyWindowLayer    = "kCGWindowLayer"
	keyWindowOnscreen = "kCGWindowIsOnscreen"
)

// windowValues is the small dictionary surface window parsing needs. The CF
// implementation reads a CFDictionary; tests use a map.
type windowValues interface {
	String(key string) string
	Number(key string) (float64, bool)
	Bool(key string) bool
	Bounds(key string) (x, y, w, h float64)
}

type cfWindowValues struct {
	cf   *cfAPI
	dict uintptr
}

func (v cfWindowValues) String(key string) string {
	k := cfKey(key)
	if k == 0 {
		return ""
	}
	ref := v.cf.dictionaryGetValue(v.dict, k)
	if ref == 0 {
		return ""
	}
	n := v.cf.stringGetLength(ref)
	if n <= 0 {
		return ""
	}
	buf := make([]byte, n*4+1)
	if v.cf.stringGetCString(ref, &buf[0], int64(len(buf)), cfStringEncodingUTF8) == 0 {
		return ""
	}
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

func (v cfWindowValues) Number(key string) (float64, bool) {
	k := cfKey(key)
	if k == 0 {
		return 0, false
	}
	ref := v.cf.dictionaryGetValue(v.dict, k)
	if ref == 0 {
		return 0, false
	}
	var value float64
	if v.cf.numberGetValue(ref, kCFNumberFloat64Type, unsafe.Pointer(&value)) == 0 {
		return 0, false
	}
	return value, true
}

func (v cfWindowValues) Bool(key string) bool {
	k := cfKey(key)
	if k == 0 {
		return false
	}
	ref := v.cf.dictionaryGetValue(v.dict, k)
	if ref == 0 || v.cf.getTypeID(ref) != v.cf.booleanGetTypeID() {
		return false
	}
	return v.cf.booleanGetValue(ref) != 0
}

func (v cfWindowValues) Bounds(key string) (x, y, w, h float64) {
	k := cfKey(key)
	if k == 0 {
		return 0, 0, 0, 0
	}
	ref := v.cf.dictionaryGetValue(v.dict, k)
	if ref == 0 {
		return 0, 0, 0, 0
	}
	sub := cfWindowValues{cf: v.cf, dict: ref}
	x, _ = sub.Number("X")
	y, _ = sub.Number("Y")
	w, _ = sub.Number("Width")
	h, _ = sub.Number("Height")
	return x, y, w, h
}

// rawWindow is the unvalidated dictionary record.
type rawWindow struct {
	id       uint32
	pid      int32
	owner    string
	name     string
	x, y     float64
	w, h     float64
	layer    int
	onScreen bool
}

func parseWindowRecord(v windowValues) (rawWindow, bool) {
	id, ok := v.Number(keyWindowNumber)
	if !ok {
		return rawWindow{}, false
	}
	pid, ok := v.Number(keyWindowOwnerPID)
	if !ok {
		return rawWindow{}, false
	}
	layer, _ := v.Number(keyWindowLayer)
	x, y, w, h := v.Bounds(keyWindowBounds)
	return rawWindow{
		id:       uint32(id),
		pid:      int32(pid),
		owner:    v.String(keyWindowOwner),
		name:     v.String(keyWindowName),
		x:        x,
		y:        y,
		w:        w,
		h:        h,
		layer:    int(layer),
		onScreen: v.Bool(keyWindowOnscreen),
	}, true
}

// usable filters a window for input and capture: it must belong to an app and
// have a non-empty frame. Unlike window() it does not require layer 0, because
// callers may address an ID they already know.
func (r rawWindow) usable() bool {
	return r.id != 0 && r.pid > 0 && r.w > 0 && r.h > 0
}

func (r rawWindow) toWindow() Window {
	return Window{
		ID:       r.id,
		PID:      r.pid,
		Owner:    r.owner,
		Name:     r.name,
		X:        r.x,
		Y:        r.y,
		W:        r.w,
		H:        r.h,
		OnScreen: r.onScreen,
	}
}

// window filters a window for List. Normal application windows use layer 0;
// zero-area and non-zero-layer records are helpers, panels and shadows.
func (r rawWindow) window() (Window, bool) {
	if !r.usable() || r.layer != 0 {
		return Window{}, false
	}
	return r.toWindow(), true
}

func (b *backend) List() ([]Window, error) {
	cg, err := coreGraphics()
	if err != nil {
		return nil, err
	}
	cf, err := coreFoundation()
	if err != nil {
		return nil, err
	}
	array := cg.windowListCopyWindowInfo(kCGWindowListOptionAll|kCGWindowListExcludeDesktopElements, kCGNullWindowID)
	if array == 0 {
		return nil, errors.New("CGWindowListCopyWindowInfo returned no array")
	}
	defer cf.release(array)
	count := cf.arrayGetCount(array)
	if count <= 0 {
		return nil, nil
	}
	windows := make([]Window, 0, int(count))
	for i := int64(0); i < count; i++ {
		dict := cf.arrayGetValueAtIndex(array, i)
		if dict == 0 {
			continue
		}
		raw, ok := parseWindowRecord(cfWindowValues{cf: cf, dict: dict})
		if !ok {
			continue
		}
		if window, keep := raw.window(); keep {
			windows = append(windows, window)
		}
	}
	return windows, nil
}

// lookupWindow fetches one record by ID. It uses the including-window option
// so it still works for an off-screen or non-layer-0 window.
func (b *backend) lookupWindow(windowID uint32) (Window, error) {
	cg, err := coreGraphics()
	if err != nil {
		return Window{}, err
	}
	cf, err := coreFoundation()
	if err != nil {
		return Window{}, err
	}
	array := cg.windowListCopyWindowInfo(kCGWindowListOptionIncludingWindow, windowID)
	if array == 0 {
		return Window{}, fmt.Errorf("window %d: CGWindowListCopyWindowInfo returned no array", windowID)
	}
	defer cf.release(array)
	count := cf.arrayGetCount(array)
	for i := int64(0); i < count; i++ {
		dict := cf.arrayGetValueAtIndex(array, i)
		if dict == 0 {
			continue
		}
		raw, ok := parseWindowRecord(cfWindowValues{cf: cf, dict: dict})
		if ok && raw.id == windowID && raw.usable() {
			return raw.toWindow(), nil
		}
	}
	return Window{}, fmt.Errorf("window %d not found", windowID)
}
