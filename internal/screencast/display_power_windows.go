//go:build windows

package screencast

import (
	"runtime"
	"sync"

	"golang.org/x/sys/windows"
)

const (
	esContinuous      = 0x80000000
	esSystemRequired  = 0x00000001
	esDisplayRequired = 0x00000002
)

var (
	modKernel32Power            = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadExecutionState = modKernel32Power.NewProc("SetThreadExecutionState")
)

type displayAwakeManager struct {
	mu      sync.Mutex
	refs    int
	reqCh   chan bool
	started bool
}

var awakeMgr displayAwakeManager

func (m *displayAwakeManager) ensureStartedLocked() {
	if m.started {
		return
	}
	m.started = true
	m.reqCh = make(chan bool, 16)
	go func() {
		// SetThreadExecutionState is thread-local on Windows; keep all calls on
		// one OS-pinned goroutine so release always clears the same thread's state.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for awake := range m.reqCh {
			if awake {
				_, _, _ = procSetThreadExecutionState.Call(uintptr(esContinuous | esSystemRequired | esDisplayRequired))
			} else {
				_, _, _ = procSetThreadExecutionState.Call(uintptr(esContinuous))
			}
		}
	}()
}

func KeepDisplayAwake() (func(), error) {
	awakeMgr.mu.Lock()
	awakeMgr.ensureStartedLocked()
	awakeMgr.refs++
	if awakeMgr.refs == 1 {
		awakeMgr.reqCh <- true
	}
	awakeMgr.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			awakeMgr.mu.Lock()
			if awakeMgr.refs > 0 {
				awakeMgr.refs--
				if awakeMgr.refs == 0 {
					awakeMgr.reqCh <- false
				}
			}
			awakeMgr.mu.Unlock()
		})
	}, nil
}
