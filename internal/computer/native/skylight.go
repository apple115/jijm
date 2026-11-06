//go:build darwin

package native

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	windowServerRecordSize = 0xF8
	focusEventKind         = 0x0D
	focusStateOffset       = 0x8A
	recordWindowIDOffset   = 0x3C
	makeKeyMarkerOffset    = 0x3A
	makeKeyMarker          = 0x10
	focusSettleDelay       = 120 * time.Millisecond
)

// skyLightAPI is the subset of the private SkyLight/Carbon process APIs used
// for focus-without-raise. Every symbol is resolved at runtime.
type skyLightAPI struct {
	mainConnectionID  func() int32
	getWindowOwner    func(int32, uint32, *int32) int32
	getConnectionPSN  func(int32, unsafe.Pointer) int32
	postEventRecordTo func(unsafe.Pointer, *byte) int32
}

var (
	skyLightOnce sync.Once
	skyLightVal  skyLightAPI
	skyLightErr  error

	getProcessForPIDOnce sync.Once
	getProcessForPIDFn   func(int32, unsafe.Pointer) int32
)

func skyLight() (*skyLightAPI, error) {
	skyLightOnce.Do(func() {
		handle, err := openFramework(skyLightFramework)
		if err != nil {
			handle, err = openFramework(skyLightFrameworkAlt)
		}
		if err != nil {
			skyLightErr = err
			return
		}
		binds := []struct {
			name string
			fn   any
		}{
			{"SLSMainConnectionID", &skyLightVal.mainConnectionID},
			{"SLSGetWindowOwner", &skyLightVal.getWindowOwner},
			{"SLSGetConnectionPSN", &skyLightVal.getConnectionPSN},
			{"SLPSPostEventRecordTo", &skyLightVal.postEventRecordTo},
		}
		for _, b := range binds {
			if err := bindFunc(handle, b.name, b.fn); err != nil {
				skyLightErr = err
				return
			}
		}
	})
	if skyLightErr != nil {
		return nil, skyLightErr
	}
	return &skyLightVal, nil
}

// carbonProcessSerialNumber loads GetProcessForPID from any loaded image. It
// is a deprecated Carbon export, still present on current systems, and only
// used when the owner-connection lookup fails.
func carbonProcessSerialNumber(pid int32, out unsafe.Pointer) int32 {
	getProcessForPIDOnce.Do(func() {
		sym, err := purego.Dlsym(purego.RTLD_DEFAULT, "GetProcessForPID")
		if err != nil {
			return
		}
		purego.RegisterFunc(&getProcessForPIDFn, sym)
	})
	if getProcessForPIDFn == nil {
		return -1
	}
	return getProcessForPIDFn(pid, out)
}

func (b *backend) focusWithoutRaise(window Window) error {
	sl, err := skyLight()
	if err != nil {
		return err
	}
	cid := sl.mainConnectionID()
	if cid == 0 {
		return errors.New("SkyLight main window-server connection unavailable")
	}
	psn, err := processSerialNumber(sl, cid, window)
	if err != nil {
		return err
	}

	// If another window of the same process is in front, defocus it first;
	// otherwise the key pair can succeed while the keyboard still routes to
	// the old window.
	var statuses []int32
	if current := b.frontWindowOfPID(window.PID, window.ID); current != 0 {
		statuses = append(statuses, postEventRecord(sl, psn, focusRecord(current, false)))
		time.Sleep(focusSettleDelay)
	}
	statuses = append(statuses, postEventRecord(sl, psn, focusRecord(window.ID, true)))
	time.Sleep(focusSettleDelay)
	statuses = append(statuses, postEventRecord(sl, psn, makeKeyRecord(window.ID, 0x01)))
	statuses = append(statuses, postEventRecord(sl, psn, makeKeyRecord(window.ID, 0x02)))
	for _, status := range statuses {
		if status != 0 {
			return fmt.Errorf("SLPSPostEventRecordTo returned %d", status)
		}
	}
	return nil
}

func processSerialNumber(sl *skyLightAPI, connection int32, window Window) ([8]byte, error) {
	var psn [8]byte
	var owner int32
	if status := sl.getWindowOwner(connection, window.ID, &owner); status == 0 && owner != 0 {
		if status := sl.getConnectionPSN(owner, unsafe.Pointer(&psn[0])); status == 0 && !zeroBytes(psn[:]) {
			return psn, nil
		}
	}
	if status := carbonProcessSerialNumber(window.PID, unsafe.Pointer(&psn[0])); status == 0 && !zeroBytes(psn[:]) {
		return psn, nil
	}
	return [8]byte{}, fmt.Errorf("no process serial number for pid %d window %d", window.PID, window.ID)
}

func zeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func (b *backend) frontWindowOfPID(pid int32, exclude uint32) uint32 {
	windows, err := b.List()
	if err != nil {
		return 0
	}
	for _, window := range windows {
		if window.PID == pid && window.ID != exclude && window.OnScreen {
			return window.ID
		}
	}
	return 0
}

func postEventRecord(sl *skyLightAPI, psn [8]byte, record [windowServerRecordSize]byte) int32 {
	return sl.postEventRecordTo(unsafe.Pointer(&psn[0]), &record[0])
}

// focusRecord builds the 248-byte Carbon event record understood by
// SLPSPostEventRecordTo. [0x04]=0xf8 size, [0x08]=0x0d focus event,
// [0x3c] window id (LE), [0x8a]=0x01 focus / 0x02 defocus.
func focusRecord(windowID uint32, focused bool) [windowServerRecordSize]byte {
	var record [windowServerRecordSize]byte
	record[0x04] = windowServerRecordSize
	record[0x08] = focusEventKind
	if focused {
		record[focusStateOffset] = 0x01
	} else {
		record[focusStateOffset] = 0x02
	}
	putUint32LE(record[:], recordWindowIDOffset, windowID)
	return record
}

// makeKeyRecord builds the 0x01/0x02 make-key pair that turns the window into
// the application's native key window.
func makeKeyRecord(windowID uint32, kind byte) [windowServerRecordSize]byte {
	var record [windowServerRecordSize]byte
	record[0x04] = windowServerRecordSize
	record[0x08] = kind
	record[makeKeyMarkerOffset] = makeKeyMarker
	for i := 0x20; i < 0x30; i++ {
		record[i] = 0xFF
	}
	putUint32LE(record[:], recordWindowIDOffset, windowID)
	return record
}

func putUint32LE(b []byte, offset int, value uint32) {
	b[offset+0] = byte(value)
	b[offset+1] = byte(value >> 8)
	b[offset+2] = byte(value >> 16)
	b[offset+3] = byte(value >> 24)
}

// focusFallback posts a pointer move into the window through the public
// CGEventPostToPid channel. It cannot guarantee key-window status the way the
// SkyLight records do, but it keeps the target associated with later input.
func (b *backend) focusFallback(window Window) error {
	cg, err := coreGraphics()
	if err != nil {
		return err
	}
	cf, err := coreFoundation()
	if err != nil {
		return err
	}
	gx, gy, lx, ly := windowPoint(window, 0.5, 0.5)
	event := cg.eventCreateMouse(0, eventMouseMoved, gx, gy, 0)
	if event == 0 {
		return errors.New("CGEventCreateMouseEvent failed")
	}
	defer cf.release(event)
	associateMouse(cg, event, window.ID, lx, ly, false)
	cg.eventPostToPid(window.PID, event)
	return nil
}

func (b *backend) Focus(windowID uint32) error {
	window, err := b.lookupWindow(windowID)
	if err != nil {
		return err
	}
	skyErr := b.focusWithoutRaise(window)
	if skyErr == nil {
		return nil
	}
	if fallbackErr := b.focusFallback(window); fallbackErr != nil {
		return fmt.Errorf("SkyLight focus failed: %v; CGEventPostToPid fallback failed: %w", skyErr, fallbackErr)
	}
	return nil
}
