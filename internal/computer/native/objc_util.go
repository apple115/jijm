//go:build darwin

package native

import (
	"errors"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

var (
	selAlloc                = objc.RegisterName("alloc")
	selInit                 = objc.RegisterName("init")
	selNew                  = objc.RegisterName("new")
	selDrain                = objc.RegisterName("drain")
	selRetain               = objc.RegisterName("retain")
	selRelease              = objc.RegisterName("release")
	selRespondsToSelector   = objc.RegisterName("respondsToSelector:")
	selLocalizedDescription = objc.RegisterName("localizedDescription")
	selUTF8String           = objc.RegisterName("UTF8String")
	selLengthOfBytes        = objc.RegisterName("lengthOfBytesUsingEncoding:")
)

const nsUTF8StringEncoding = 4

func objcClass(name string) objc.Class {
	return objc.GetClass(name)
}

func respondsTo(id objc.ID, sel objc.SEL) bool {
	if id == 0 {
		return false
	}
	return objc.Send[bool](id, selRespondsToSelector, sel)
}

func releaseObject(id objc.ID) {
	if id != 0 {
		id.Send(selRelease)
	}
}

func objcError(id objc.ID) error {
	if id == 0 {
		return nil
	}
	if text := objcString(id.Send(selLocalizedDescription)); text != "" {
		return errors.New(text)
	}
	return errors.New("Objective-C call failed")
}

// objcString copies an NSString into Go memory.
func objcString(id objc.ID) string {
	if id == 0 {
		return ""
	}
	ptr := id.Send(selUTF8String)
	if ptr == 0 {
		return ""
	}
	n := id.Send(selLengthOfBytes, uintptr(nsUTF8StringEncoding))
	if n == 0 {
		return ""
	}
	return string(goBytes(uintptr(ptr), int(n)))
}

// goBytes views C memory at addr as a Go byte slice. The uintptr -> pointer
// conversion goes through a pointer-sized slot so go vet can see it is a
// deliberate round trip (the same pattern used by purego/objc consumers).
func goBytes(addr uintptr, n int) []byte {
	if addr == 0 || n <= 0 {
		return nil
	}
	var p *byte
	*(*uintptr)(unsafe.Pointer(&p)) = addr
	return unsafe.Slice(p, n)
}

// withPool runs fn on a locked OS thread inside an autorelease pool, matching
// the pattern in internal/app/notification_darwin.go.
func withPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(selNew)
	defer pool.Send(selDrain)
	fn()
}
