//go:build !darwin || ios

package platform

import "context"

// NotificationAuthorization is currently macOS-only. Do not infer
// authorization or prompt from automatic events on another platform.
func NotificationAuthorization(context.Context, bool) (NotificationAuth, error) {
	return NotificationUnavailable, nil
}

func PlayCompletionSound() bool { return false }

func RegisterNotificationActions(func(string, string)) {}

func ShowApprovalNotification(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}
