//go:build darwin && !ios

package platform

import (
	"context"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const approvalCategory = "jijm.approval"

var approvalDelegateReady atomic.Bool
var registerAuthorizedApprovalCategory sync.Once

// RegisterNotificationActions hooks AppKit's launch notification. At that
// point MyGo has installed its delegate and macOS can still deliver the
// response that launched the app. Default clicks and foreground presentation
// keep MyGo's existing behavior through the superclass.
func RegisterNotificationActions(handle func(id, action string)) {
	withNotificationPool(func() {
		center := notificationClass("NSNotificationCenter").Send(objc.RegisterName("defaultCenter"))
		block := objc.NewBlock(func(_ objc.Block, _ objc.ID) { installApprovalDelegate(handle) })
		center.Send(objc.RegisterName("addObserverForName:object:queue:usingBlock:"),
			notificationString("NSApplicationWillFinishLaunchingNotification"), uintptr(0), uintptr(0), uintptr(block))
		block.Release()
	})
}

func installApprovalDelegate(handle func(string, string)) {
	if approvalDelegateReady.Load() || notificationClass("UNUserNotificationCenter") == 0 {
		return
	}
	center := nativeNotificationCenterIfPackaged()
	if center == 0 {
		return
	}
	delegate := center.Send(objc.RegisterName("delegate"))
	if delegate == 0 {
		return
	}
	response := objc.RegisterName("userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:")
	class, err := objc.RegisterClass("JijmNotificationDelegate", delegate.Class(), nil, nil, []objc.MethodDef{{
		Cmd: response,
		Fn: func(self objc.ID, cmd objc.SEL, center, response objc.ID, completion uintptr) {
			action := notificationGoString(response.Send(objc.RegisterName("actionIdentifier")))
			if action != NotificationAllowOnce && action != NotificationDeny {
				self.SendSuper(cmd, center, response, completion)
				return
			}
			request := response.Send(objc.RegisterName("notification")).Send(objc.RegisterName("request"))
			id := notificationGoString(request.Send(objc.RegisterName("identifier")))
			if completion != 0 {
				block := *(**[3]uintptr)(unsafe.Pointer(&completion))
				purego.SyscallN(block[2], completion)
			}
			// The system may call on a background queue, including during launch.
			go handle(id, action)
		},
	}})
	if err != nil {
		log.Printf("macOS notification actions: %v", err)
		return
	}
	// Keep the +1 retain for the lifetime of the process; the center's
	// delegate property is weak.
	center.Send(objc.RegisterName("setDelegate:"), objc.ID(class).Send(objc.RegisterName("new")))
	registerApprovalCategory(center)
	approvalDelegateReady.Store(true)
}

func registerApprovalCategory(center objc.ID) {
	const authenticationRequired = uintptr(1)
	action := func(id, title string) objc.ID {
		return notificationClass("UNNotificationAction").Send(objc.RegisterName("actionWithIdentifier:title:options:"),
			notificationString(id), notificationString(title), authenticationRequired)
	}
	actions := notificationClass("NSMutableArray").Send(objc.RegisterName("arrayWithCapacity:"), uintptr(2))
	actions.Send(objc.RegisterName("addObject:"), action(NotificationAllowOnce, "允许一次"))
	actions.Send(objc.RegisterName("addObject:"), action(NotificationDeny, "拒绝"))
	category := notificationClass("UNNotificationCategory").Send(objc.RegisterName("categoryWithIdentifier:actions:intentIdentifiers:options:"),
		notificationString(approvalCategory), actions, notificationClass("NSArray").Send(objc.RegisterName("array")), uintptr(0))
	center.Send(objc.RegisterName("setNotificationCategories:"), notificationClass("NSSet").Send(objc.RegisterName("setWithObject:"), category))
}

func ShowApprovalNotification(ctx context.Context, id, title, body, group string) (bool, error) {
	if !approvalDelegateReady.Load() {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	done := make(chan error, 1)
	withNotificationPool(func() {
		center := nativeNotificationCenter()
		// The caller has confirmed authorization. Re-register here in case
		// launch-time registration ran before the app had system permission.
		registerAuthorizedApprovalCategory.Do(func() { registerApprovalCategory(center) })
		content := notificationClass("UNMutableNotificationContent").Send(objc.RegisterName("new"))
		defer content.Send(objc.RegisterName("release"))
		content.Send(objc.RegisterName("setTitle:"), notificationString(title))
		content.Send(objc.RegisterName("setBody:"), notificationString(body))
		content.Send(objc.RegisterName("setThreadIdentifier:"), notificationString(group))
		content.Send(objc.RegisterName("setCategoryIdentifier:"), notificationString(approvalCategory))
		content.Send(objc.RegisterName("setSound:"), notificationClass("UNNotificationSound").Send(objc.RegisterName("defaultSound")))
		request := notificationClass("UNNotificationRequest").Send(objc.RegisterName("requestWithIdentifier:content:trigger:"),
			notificationString(id), content, uintptr(0))
		block := objc.NewBlock(func(_ objc.Block, nsErr objc.ID) {
			var err error
			if nsErr != 0 {
				err = errors.New(notificationGoString(nsErr.Send(objc.RegisterName("localizedDescription"))))
			}
			if ctx.Err() != nil {
				withNotificationPool(func() {
					ids := notificationClass("NSArray").Send(objc.RegisterName("arrayWithObject:"), notificationString(id))
					center.Send(objc.RegisterName("removePendingNotificationRequestsWithIdentifiers:"), ids)
					center.Send(objc.RegisterName("removeDeliveredNotificationsWithIdentifiers:"), ids)
				})
			}
			done <- err
		})
		defer block.Release()
		center.Send(objc.RegisterName("addNotificationRequest:withCompletionHandler:"), request, uintptr(block))
	})
	select {
	case err := <-done:
		return true, err
	case <-ctx.Done():
		return true, ctx.Err()
	}
}

func nativeNotificationCenterIfPackaged() objc.ID {
	bundle := notificationClass("NSBundle").Send(objc.RegisterName("mainBundle"))
	if bundle.Send(objc.RegisterName("bundleIdentifier")) == 0 {
		return 0
	}
	return nativeNotificationCenter()
}

func notificationClass(name string) objc.ID {
	return objc.ID(objc.GetClass(name))
}

func notificationString(s string) objc.ID {
	return notificationClass("NSString").Send(objc.RegisterName("stringWithUTF8String:"), s)
}

func notificationGoString(value objc.ID) string {
	ptr := value.Send(objc.RegisterName("UTF8String"))
	n := value.Send(objc.RegisterName("lengthOfBytesUsingEncoding:"), uintptr(4))
	if ptr == 0 || n == 0 {
		return ""
	}
	return string(unsafe.Slice(*(**byte)(unsafe.Pointer(&ptr)), int(n)))
}
