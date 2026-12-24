//go:build !darwin || ios

package platform

import "context"

func NotificationAuthorization(context.Context, bool) (NotificationAuth, error) {
	return NotificationUnavailable, nil
}

func PlayCompletionSound() bool { return false }

func RegisterNotificationActions(func(string, string)) {}

func ShowApprovalNotification(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}
