//go:build !darwin || ios

package screencast

// ScreenLocked reports whether the console session is locked. Only macOS has
// a lock-screen state that the host runtime knows how to unlock.
func ScreenLocked() bool { return false }
