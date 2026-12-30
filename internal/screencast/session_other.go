//go:build (!darwin || ios) && !windows

package screencast

func ScreenLocked() bool { return false }
