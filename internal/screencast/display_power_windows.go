//go:build windows

package screencast

import (
	"sync"

	"golang.org/x/sys/windows"
)

const (
	esContinuous      = 0x80000000
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002
)

var (
	modKernel32Power             = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadExecutionState  = modKernel32Power.NewProc("SetThreadExecutionState")
)

func KeepDisplayAwake() (func(), error) {
	_, _, _ = procSetThreadExecutionState.Call(uintptr(esContinuous | esSystemRequired | esDisplayRequired))
	var once sync.Once
	return func() {
		once.Do(func() {
			_, _, _ = procSetThreadExecutionState.Call(uintptr(esContinuous))
		})
	}, nil
}
