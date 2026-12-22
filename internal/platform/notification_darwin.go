//go:build darwin && !ios

package platform

import (
	"context"
	"errors"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// PlayCompletionSound starts the short system chime without requesting banner permission.
func PlayCompletionSound() bool {
	var playing bool
	withNotificationPool(func() {
		sound := notificationClass("NSSound").Send(objc.RegisterName("soundNamed:"), notificationString("Tink"))
		playing = sound != 0 && sound.Send(objc.RegisterName("play")) != 0
	})
	return playing
}

// NotificationAuthorization queries (and optionally requests) macOS
// UNUserNotificationCenter authorization without replacing mygo's click
// delegate. The framework is already loaded by mygo before a window exists.
func NotificationAuthorization(ctx context.Context, request bool) (NotificationAuth, error) {
	access, err := readNativeNotificationAuthorization(ctx)
	if err != nil || !request || access != NotificationNotDetermined {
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
			return NotificationUnknown, err
		}
		return readNativeNotificationAuthorization(ctx)
	case <-ctx.Done():
		return NotificationUnknown, ctx.Err()
	}
}

func readNativeNotificationAuthorization(ctx context.Context) (NotificationAuth, error) {
	if err := ctx.Err(); err != nil {
		return NotificationUnknown, err
	}
	answer := make(chan NotificationAuth, 1)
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
		return NotificationUnknown, ctx.Err()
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

func notificationAccessFromNative(status uint64, banners bool) NotificationAuth {
	switch status {
	case 0:
		return NotificationNotDetermined
	case 1:
		return NotificationDenied
	case 2, 4: // authorized / ephemeral
		if banners {
			return NotificationAuthorized
		}
		return NotificationQuiet
	case 3: // provisional
		return NotificationQuiet
	default:
		return NotificationUnknown
	}
}
