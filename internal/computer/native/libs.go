//go:build darwin

package native

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	frameworkCoreGraphics     = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"
	frameworkCoreFoundation   = "/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation"
	frameworkCoreMedia        = "/System/Library/Frameworks/CoreMedia.framework/CoreMedia"
	frameworkCoreVideo        = "/System/Library/Frameworks/CoreVideo.framework/CoreVideo"
	frameworkApplicationSvcs  = "/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices"
	frameworkScreenCaptureKit = "/System/Library/Frameworks/ScreenCaptureKit.framework/ScreenCaptureKit"
	libSystem                 = "/usr/lib/libSystem.B.dylib"

	skyLightFramework                   = "/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight"
	skyLightFrameworkAlt                = "/System/Library/PrivateFrameworks/SkyLight.framework/Versions/A/SkyLight"
	cfStringEncodingUTF8                = 0x08000100
	kCFNumberSInt64Type                 = 4
	kCFNumberFloat64Type                = 6
	kCGWindowListOptionAll              = 0
	kCGWindowListExcludeDesktopElements = 1 << 4
	kCGNullWindowID                     = 0
)

func openFramework(path string) (uintptr, error) {
	handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", path, err)
	}
	return handle, nil
}

// bindFunc is RegisterLibFunc with missing symbols reported as errors instead
// of panics. Optional SPIs (CGEventSetWindowLocation, SkyLight) rely on that.
func bindFunc(handle uintptr, name string, fn any) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%s: %v", name, recovered)
		}
	}()
	purego.RegisterLibFunc(fn, handle, name)
	return nil
}

// ---------------------------------------------------------------------------
// CoreFoundation

type cfAPI struct {
	release                 func(uintptr)
	arrayGetCount           func(uintptr) int64
	arrayGetValueAtIndex    func(uintptr, int64) uintptr
	dictionaryGetValue      func(uintptr, uintptr) uintptr
	numberGetValue          func(uintptr, int32, unsafe.Pointer) uint8
	stringGetLength         func(uintptr) int64
	stringGetCString        func(uintptr, *byte, int64, uint32) uint8
	stringCreateWithCString func(uintptr, string, uint32) uintptr
	booleanGetValue         func(uintptr) uint8
	getTypeID               func(uintptr) uintptr
	booleanGetTypeID        func() uintptr
	numberGetTypeID         func() uintptr
}

var (
	cfOnce sync.Once
	cfVal  cfAPI
	cfErr  error
)

func coreFoundation() (*cfAPI, error) {
	cfOnce.Do(func() {
		handle, err := openFramework(frameworkCoreFoundation)
		if err != nil {
			cfErr = err
			return
		}
		binds := []struct {
			name string
			fn   any
		}{
			{"CFRelease", &cfVal.release},
			{"CFArrayGetCount", &cfVal.arrayGetCount},
			{"CFArrayGetValueAtIndex", &cfVal.arrayGetValueAtIndex},
			{"CFDictionaryGetValue", &cfVal.dictionaryGetValue},
			{"CFNumberGetValue", &cfVal.numberGetValue},
			{"CFStringGetLength", &cfVal.stringGetLength},
			{"CFStringGetCString", &cfVal.stringGetCString},
			{"CFStringCreateWithCString", &cfVal.stringCreateWithCString},
			{"CFBooleanGetValue", &cfVal.booleanGetValue},
			{"CFGetTypeID", &cfVal.getTypeID},
			{"CFBooleanGetTypeID", &cfVal.booleanGetTypeID},
			{"CFNumberGetTypeID", &cfVal.numberGetTypeID},
		}
		for _, b := range binds {
			if err := bindFunc(handle, b.name, b.fn); err != nil {
				cfErr = err
				return
			}
		}
	})
	if cfErr != nil {
		return nil, cfErr
	}
	return &cfVal, nil
}

var cfKeyCache sync.Map // string -> uintptr

func cfKey(name string) uintptr {
	if ref, ok := cfKeyCache.Load(name); ok {
		return ref.(uintptr)
	}
	cf, err := coreFoundation()
	if err != nil {
		return 0
	}
	ref := cf.stringCreateWithCString(0, name, cfStringEncodingUTF8)
	if ref != 0 {
		cfKeyCache.Store(name, ref)
	}
	return ref
}

// ---------------------------------------------------------------------------
// CoreGraphics: window enumeration, permissions and event synthesis

type cgAPI struct {
	windowListCopyWindowInfo func(uint32, uint32) uintptr

	preflightScreenCaptureAccess func() bool
	requestScreenCaptureAccess   func() bool
	preflightPostEventAccess     func() bool

	eventCreateMouse          func(uintptr, uint32, float64, float64, uint32) uintptr
	eventCreateKeyboard       func(uintptr, uint16, bool) uintptr
	eventCreateScrollWheel    func(uintptr, uint32, uint32, int32, int32, int32) uintptr
	eventSetIntegerValueField func(uintptr, uint32, int64)
	eventSetFlags             func(uintptr, uint64)
	eventKeyboardSetUnicode   func(uintptr, uint64, *uint16)
	eventSetLocation          func(uintptr, float64, float64)
	eventSetWindowLocation    func(uintptr, float64, float64) // exported but not public API
	eventPostToPid            func(int32, uintptr)
}

var (
	cgOnce sync.Once
	cgVal  cgAPI
	cgErr  error
)

func coreGraphics() (*cgAPI, error) {
	cgOnce.Do(func() {
		handle, err := openFramework(frameworkCoreGraphics)
		if err != nil {
			cgErr = err
			return
		}
		binds := []struct {
			name string
			fn   any
		}{
			{"CGWindowListCopyWindowInfo", &cgVal.windowListCopyWindowInfo},
			{"CGPreflightScreenCaptureAccess", &cgVal.preflightScreenCaptureAccess},
			{"CGRequestScreenCaptureAccess", &cgVal.requestScreenCaptureAccess},
			{"CGPreflightPostEventAccess", &cgVal.preflightPostEventAccess},
			{"CGEventCreateMouseEvent", &cgVal.eventCreateMouse},
			{"CGEventCreateKeyboardEvent", &cgVal.eventCreateKeyboard},
			{"CGEventCreateScrollWheelEvent2", &cgVal.eventCreateScrollWheel},
			{"CGEventSetIntegerValueField", &cgVal.eventSetIntegerValueField},
			{"CGEventSetFlags", &cgVal.eventSetFlags},
			{"CGEventKeyboardSetUnicodeString", &cgVal.eventKeyboardSetUnicode},
			{"CGEventSetLocation", &cgVal.eventSetLocation},
			{"CGEventPostToPid", &cgVal.eventPostToPid},
		}
		for _, b := range binds {
			if err := bindFunc(handle, b.name, b.fn); err != nil {
				cgErr = err
				return
			}
		}
		// CGEventSetWindowLocation is exported by CoreGraphics but absent from
		// the public headers. It is an enhancement, not a requirement.
		_ = bindFunc(handle, "CGEventSetWindowLocation", &cgVal.eventSetWindowLocation)
	})
	if cgErr != nil {
		return nil, cgErr
	}
	return &cgVal, nil
}

// ---------------------------------------------------------------------------
// ApplicationServices

type appServicesAPI struct {
	axIsProcessTrusted func() bool
}

var (
	appServicesOnce sync.Once
	appServicesVal  appServicesAPI
	appServicesErr  error
)

func applicationServices() (*appServicesAPI, error) {
	appServicesOnce.Do(func() {
		handle, err := openFramework(frameworkApplicationSvcs)
		if err != nil {
			appServicesErr = err
			return
		}
		if err := bindFunc(handle, "AXIsProcessTrusted", &appServicesVal.axIsProcessTrusted); err != nil {
			appServicesErr = err
		}
	})
	if appServicesErr != nil {
		return nil, appServicesErr
	}
	return &appServicesVal, nil
}

// ---------------------------------------------------------------------------
// CoreMedia / CoreVideo

type mediaAPI struct {
	sampleBufferGetImageBuffer   func(uintptr) uintptr
	sampleBufferGetAttachments   func(uintptr, uint8) uintptr
	pixelBufferLockBaseAddress   func(uintptr, uint64) int32
	pixelBufferUnlockBaseAddress func(uintptr, uint64) int32
	pixelBufferGetBaseAddress    func(uintptr) uintptr
	pixelBufferGetWidth          func(uintptr) uintptr
	pixelBufferGetHeight         func(uintptr) uintptr
	pixelBufferGetBytesPerRow    func(uintptr) uintptr
	pixelBufferGetPixelFormat    func(uintptr) uint32
}

var (
	mediaOnce sync.Once
	mediaVal  mediaAPI
	mediaErr  error
)

func media() (*mediaAPI, error) {
	mediaOnce.Do(func() {
		cmHandle, err := openFramework(frameworkCoreMedia)
		if err != nil {
			mediaErr = err
			return
		}
		cvHandle, err := openFramework(frameworkCoreVideo)
		if err != nil {
			mediaErr = err
			return
		}
		binds := []struct {
			handle uintptr
			name   string
			fn     any
		}{
			{cmHandle, "CMSampleBufferGetImageBuffer", &mediaVal.sampleBufferGetImageBuffer},
			{cmHandle, "CMSampleBufferGetSampleAttachmentsArray", &mediaVal.sampleBufferGetAttachments},
			{cvHandle, "CVPixelBufferLockBaseAddress", &mediaVal.pixelBufferLockBaseAddress},
			{cvHandle, "CVPixelBufferUnlockBaseAddress", &mediaVal.pixelBufferUnlockBaseAddress},
			{cvHandle, "CVPixelBufferGetBaseAddress", &mediaVal.pixelBufferGetBaseAddress},
			{cvHandle, "CVPixelBufferGetWidth", &mediaVal.pixelBufferGetWidth},
			{cvHandle, "CVPixelBufferGetHeight", &mediaVal.pixelBufferGetHeight},
			{cvHandle, "CVPixelBufferGetBytesPerRow", &mediaVal.pixelBufferGetBytesPerRow},
			{cvHandle, "CVPixelBufferGetPixelFormatType", &mediaVal.pixelBufferGetPixelFormat},
		}
		for _, b := range binds {
			if err := bindFunc(b.handle, b.name, b.fn); err != nil {
				mediaErr = err
				return
			}
		}
	})
	if mediaErr != nil {
		return nil, mediaErr
	}
	return &mediaVal, nil
}

// ---------------------------------------------------------------------------
// libdispatch

var (
	dispatchOnce        sync.Once
	dispatchCreateQueue func(string, uintptr) uintptr
	dispatchErr         error
)

func dispatchQueueCreate() (func(string, uintptr) uintptr, error) {
	dispatchOnce.Do(func() {
		handle, err := openFramework(libSystem)
		if err != nil {
			dispatchErr = err
			return
		}
		if err := bindFunc(handle, "dispatch_queue_create", &dispatchCreateQueue); err != nil {
			dispatchErr = err
		}
	})
	if dispatchErr != nil {
		return nil, dispatchErr
	}
	return dispatchCreateQueue, nil
}

// ---------------------------------------------------------------------------
// ScreenCaptureKit

var (
	sckOnce   sync.Once
	sckHandle uintptr
	sckErr    error
)

// screenCaptureKit loads ScreenCaptureKit and returns its dlopen handle, which
// stays valid for the life of the process and is also used to resolve the
// framework's exported constants.
func screenCaptureKit() (uintptr, error) {
	sckOnce.Do(func() {
		handle, err := openFramework(frameworkScreenCaptureKit)
		if err != nil {
			sckErr = err
			return
		}
		sckHandle = handle
		for _, name := range []string{"SCShareableContent", "SCContentFilter", "SCStreamConfiguration", "SCStream"} {
			if objcClass(name) == 0 {
				sckErr = errors.New("ScreenCaptureKit class " + name + " unavailable")
				return
			}
		}
	})
	if sckErr != nil {
		return 0, sckErr
	}
	return sckHandle, nil
}
