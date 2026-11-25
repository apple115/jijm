//go:build !darwin

package platform

import "context"

// NotificationAuthorization is currently macOS-only. Do not infer
// authorization or prompt from automatic events on another platform.
func NotificationAuthorization(context.Context, bool) (NotificationAuth, error) {
	return NotificationUnavailable, nil
}
