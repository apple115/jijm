//go:build darwin && !ios

package screencast

import (
	"sync"
	"unsafe"
)

type sessionAPI struct {
	rootEntry      func(uint32) uint32
	createProperty func(uint32, unsafe.Pointer, unsafe.Pointer, uint32) unsafe.Pointer
	objectRelease  func(uint32) int32
	stringCreate   func(unsafe.Pointer, string, uint32) unsafe.Pointer
	cfRelease      func(unsafe.Pointer)
	cfGetTypeID    func(unsafe.Pointer) uintptr
	booleanTypeID  func() uintptr
	booleanValue   func(unsafe.Pointer) uint8
}

var loadSession = sync.OnceValues(func() (*sessionAPI, error) {
	api := &sessionAPI{}
	iokit, err := openFramework(frameworkIOKit)
	if err != nil {
		return nil, err
	}
	for name, target := range map[string]any{
		"IORegistryGetRootEntry":          &api.rootEntry,
		"IORegistryEntryCreateCFProperty": &api.createProperty,
		"IOObjectRelease":                 &api.objectRelease,
	} {
		if err := bindFunc(iokit, name, target); err != nil {
			return nil, err
		}
	}
	cf, err := openFramework(frameworkCoreFoundation)
	if err != nil {
		return nil, err
	}
	for name, target := range map[string]any{
		"CFStringCreateWithCString": &api.stringCreate,
		"CFRelease":                 &api.cfRelease,
		"CFGetTypeID":               &api.cfGetTypeID,
		"CFBooleanGetTypeID":        &api.booleanTypeID,
		"CFBooleanGetValue":         &api.booleanValue,
	} {
		if err := bindFunc(cf, name, target); err != nil {
			return nil, err
		}
	}
	return api, nil
})

// ScreenLocked reports whether the logged-in macOS session currently shows
// the lock screen. A failure to read the console state is treated as unlocked
// so callers never capture input based on a guessed lock state.
func ScreenLocked() bool {
	api, err := loadSession()
	if err != nil {
		return false
	}
	root := api.rootEntry(0)
	if root == 0 {
		return false
	}
	defer api.objectRelease(root)
	key := api.stringCreate(nil, "IOConsoleLocked", cfStringEncodingUTF8)
	if key == nil {
		return false
	}
	defer api.cfRelease(key)
	value := api.createProperty(root, key, nil, 0)
	if value == nil {
		return false
	}
	defer api.cfRelease(value)
	if api.cfGetTypeID(value) != api.booleanTypeID() {
		return false
	}
	return api.booleanValue(value) != 0
}
