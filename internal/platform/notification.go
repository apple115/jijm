package platform

const (
	NotificationAllowOnce = "jijm.approval.allow-once"
	NotificationDeny      = "jijm.approval.deny"
)

// NotificationAuth is the OS-level notification authorization status.
type NotificationAuth uint8

const (
	NotificationUnknown NotificationAuth = iota
	NotificationUnavailable
	NotificationNotDetermined
	NotificationDenied
	NotificationAuthorized
	NotificationQuiet
)
