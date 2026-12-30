//go:build windows

package screencast

import "golang.org/x/sys/windows"

var (
	modUser32Session     = windows.NewLazySystemDLL("user32.dll")
	procOpenInputDesktop = modUser32Session.NewProc("OpenInputDesktop")
	procCloseDesktop     = modUser32Session.NewProc("CloseDesktop")
)

const desktopSwitchDesktop = 0x0100

// ScreenLocked reports whether the interactive desktop is currently switched
// away (lock screen / UAC secure desktop).
func ScreenLocked() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopSwitchDesktop)
	if h == 0 {
		return true
	}
	_, _, _ = procCloseDesktop.Call(h)
	return false
}
