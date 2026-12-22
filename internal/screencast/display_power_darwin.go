//go:build darwin && !ios

package screencast

import (
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"
)

const frameworkIOKit = "/System/Library/Frameworks/IOKit.framework/IOKit"

type displayPowerAPI struct {
	declareUserActivity func(name uintptr, userType uint32, id *uint32) int32
	createWithName      func(assertionType uintptr, level uint32, name uintptr, id *uint32) int32
	releaseAssertion    func(id uint32) int32
	stringCreate        func(allocator unsafe.Pointer, value string, encoding uint32) uintptr
	cfRelease           func(ref uintptr)
	mainDisplayID       func() uint32
	displayIsAsleep     func(displayID uint32) uint32
}

var loadDisplayPower = sync.OnceValues(func() (*displayPowerAPI, error) {
	api := &displayPowerAPI{}
	iokit, err := openFramework(frameworkIOKit)
	if err != nil {
		return nil, err
	}
	for name, target := range map[string]any{
		"IOPMAssertionDeclareUserActivity": &api.declareUserActivity,
		"IOPMAssertionCreateWithName":      &api.createWithName,
		"IOPMAssertionRelease":             &api.releaseAssertion,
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
	} {
		if err := bindFunc(cf, name, target); err != nil {
			return nil, err
		}
	}
	cg, err := openFramework(frameworkCoreGraphics)
	if err != nil {
		return nil, err
	}
	if err := bindFunc(cg, "CGMainDisplayID", &api.mainDisplayID); err != nil {
		return nil, err
	}
	if err := bindFunc(cg, "CGDisplayIsAsleep", &api.displayIsAsleep); err != nil {
		return nil, err
	}
	return api, nil
})

// KeepDisplayAwake wakes the physical display and holds a display-sleep
// assertion until the returned release function runs. ScreenCaptureKit does
// not deliver virtual-display samples while the Mac's physical display sleeps.
func KeepDisplayAwake() (func(), error) {
	api, err := loadDisplayPower()
	if err != nil {
		return nil, err
	}
	name := api.stringCreate(nil, "jijm screen cast", cfStringEncodingUTF8)
	if name == 0 {
		return nil, errors.New("cannot create display activity name")
	}
	defer api.cfRelease(name)
	assertionType := api.stringCreate(nil, "PreventUserIdleDisplaySleep", cfStringEncodingUTF8)
	if assertionType == 0 {
		return nil, errors.New("cannot create display assertion type")
	}
	defer api.cfRelease(assertionType)

	var activityID uint32
	if kr := api.declareUserActivity(name, 0, &activityID); kr != 0 {
		return nil, fmt.Errorf("IOPMAssertionDeclareUserActivity: 0x%x", uint32(kr))
	}
	var assertionID uint32
	if kr := api.createWithName(assertionType, 255, name, &assertionID); kr != 0 {
		if activityID != 0 {
			api.releaseAssertion(activityID)
		}
		return nil, fmt.Errorf("IOPMAssertionCreateWithName: 0x%x", uint32(kr))
	}

	// Capture starts as soon as the backend returns, so wait for WindowServer
	// to finish powering the physical display before the stream opens.
	if mainID := api.mainDisplayID(); mainID != 0 {
		deadline := time.Now().Add(2 * time.Second)
		for api.displayIsAsleep(mainID) != 0 && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			api.releaseAssertion(assertionID)
			if activityID != 0 {
				api.releaseAssertion(activityID)
			}
		})
	}, nil
}
