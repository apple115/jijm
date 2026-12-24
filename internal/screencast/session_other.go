//go:build !darwin || ios

package screencast

func ScreenLocked() bool { return false }
