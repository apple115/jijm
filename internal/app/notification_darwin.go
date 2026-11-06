//go:build darwin

package app

import (
	"context"
	"errors"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// mygo exposes delivery but no permission query. This small read/request
// bridge uses the same UNUserNotificationCenter without replacing its click
// delegate. The framework is already loaded by mygo before a window exists.
func nativeNotificationAuthorization(ctx context.Context, request bool) (notificationAuthorization, error) {
	access, err := readNativeNotificationAuthorization(ctx)
	if err != nil || !request || access != notificationNotDetermined {
		return access, err
	}
	answer := make(chan error, 1)
	withNotificationPool(func() {
		block := objc.NewBlock(func(_ objc.Block, granted bool, nsErr objc.ID) {
			var err error
			if nsErr != 0 {
				text := nsErr.Send(objc.RegisterName("localizedDescription"))
				ptr := text.Send(objc.RegisterName("UTF8String"))
				n := text.Send(objc.RegisterName("lengthOfBytesUsingEncoding:"), uintptr(4))
				if ptr != 0 && n != 0 {
					err = errors.New(string(unsafe.Slice(*(**byte)(unsafe.Pointer(&ptr)), int(n))))
				} else {
					err = errors.New("macOS 通知授权失败")
				}
			}
			answer <- err
		})
		nativeNotificationCenter().Send(objc.RegisterName("requestAuthorizationWithOptions:completionHandler:"),
			uintptr(1<<0|1<<1|1<<2), uintptr(block))
		block.Release() // the system retains the asynchronous block
	})
	select {
	case err := <-answer:
		if err != nil {
			return notificationUnknown, err
		}
		return readNativeNotificationAuthorization(ctx)
	case <-ctx.Done():
		return notificationUnknown, ctx.Err()
	}
}

func readNativeNotificationAuthorization(ctx context.Context) (notificationAuthorization, error) {
	if err := ctx.Err(); err != nil {
		return notificationUnknown, err
	}
	answer := make(chan notificationAuthorization, 1)
	withNotificationPool(func() {
		block := objc.NewBlock(func(_ objc.Block, settings objc.ID) {
			status := settings.Send(objc.RegisterName("authorizationStatus"))
			alerts := settings.Send(objc.RegisterName("alertSetting"))
			style := settings.Send(objc.RegisterName("alertStyle"))
			answer <- notificationAccessFromNative(uint64(status), alerts == 2 && style != 0)
		})
		nativeNotificationCenter().Send(objc.RegisterName("getNotificationSettingsWithCompletionHandler:"), uintptr(block))
		block.Release()
	})
	select {
	case access := <-answer:
		return access, nil
	case <-ctx.Done():
		return notificationUnknown, ctx.Err()
	}
}

func nativeNotificationCenter() objc.ID {
	return objc.ID(objc.GetClass("UNUserNotificationCenter")).Send(objc.RegisterName("currentNotificationCenter"))
}

func withNotificationPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))
	fn()
}

func notificationAccessFromNative(status uint64, banners bool) notificationAuthorization {
	switch status {
	case 0:
		return notificationNotDetermined
	case 1:
		return notificationDenied
	case 2, 4: // authorized / ephemeral
		if banners {
			return notificationAuthorized
		}
		return notificationQuiet
	case 3: // provisional
		return notificationQuiet
	default:
		return notificationUnknown
	}
}
