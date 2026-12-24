//go:build darwin && !ios

package screencast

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
	selRelease              = objc.RegisterName("release")
	selLocalizedDescription = objc.RegisterName("localizedDescription")
	selUTF8String           = objc.RegisterName("UTF8String")
	selLengthOfBytes        = objc.RegisterName("lengthOfBytesUsingEncoding:")
)

const nsUTF8StringEncoding = 4

func objcPointer(id objc.ID) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&id))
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

func goBytes(addr uintptr, n int) []byte {
	if addr == 0 || n <= 0 {
		return nil
	}
	var p *byte
	*(*uintptr)(unsafe.Pointer(&p)) = addr
	return unsafe.Slice(p, n)
}

func withPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(selNew)
	defer pool.Send(selDrain)
	fn()
}
