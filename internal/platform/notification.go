package platform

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
