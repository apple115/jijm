//go:build !darwin

package app

import "context"

// The permission and settings integration is currently macOS-only. Do not
// infer authorization or prompt from automatic events on another platform.
func nativeNotificationAuthorization(context.Context, bool) (notificationAuthorization, error) {
	return notificationUnavailable, nil
}
