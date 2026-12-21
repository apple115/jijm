package main

import (
	"fmt"
	"sync"
	"time"

	"jijm/internal/screencast"
)

var (
	screenUnlockWait     = 5 * time.Second
	screenLocked         = screencast.ScreenLocked
	readUnlockPassword   = loadSavedUnlockPassword
	writeUnlockPassword  = saveUnlockPassword
	removeUnlockPassword = deleteUnlockPassword
)

// unlockMemory observes keystrokes typed on the macOS lock screen. Once an
// Enter is followed by the session unlocking, that exact attempt is stored in
// the Mac's Keychain and replayed at the start of later screen casts.
type unlockMemory struct {
	mu          sync.Mutex
	typed       []rune
	pending     string
	autoAttempt string
	autoRunning bool
	password    string
	loaded      bool
}

type unlockController struct {
	screencast.Controller
	runtime *hostRuntime
}

func (c *unlockController) Send(input screencast.Input) error {
	tracked := input.Action == "text" || (input.Action == "key" &&
		(input.Key == "backspace" || input.Key == "enter" || input.Key == "esc"))
	locked := tracked && screenLocked()
	err := c.Controller.Send(input)
	if input.Action == "click" || input.Action == "click2" || input.Action == "double" || input.Action == "right" {
		c.runtime.logInfo(fmt.Sprintf("screen cast input %s x=%.3f y=%.3f err=%v", input.Action, input.X, input.Y, err), nil)
	}
	if err == nil && tracked {
		c.runtime.observeUnlockInput(input, locked)
	}
	return err
}

func (r *hostRuntime) wrapScreenController(controller screencast.Controller) screencast.Controller {
	if controller == nil {
		return nil
	}
	return &unlockController{Controller: controller, runtime: r}
}

func (r *hostRuntime) observeUnlockInput(input screencast.Input, locked bool) {
	u := &r.unlock
	if !locked {
		u.mu.Lock()
		u.typed = nil
		u.mu.Unlock()
		return
	}
	candidate := ""
	u.mu.Lock()
	switch input.Action {
	case "text":
		u.typed = append(u.typed, []rune(input.Text)...)
	case "key":
		switch input.Key {
		case "backspace":
			if n := len(u.typed); n > 0 {
				u.typed = u.typed[:n-1]
			}
		case "esc":
			u.typed = nil
		case "enter":
			candidate = string(u.typed)
			u.typed = nil
			if candidate != "" {
				u.pending = candidate
			} else {
				u.pending = ""
			}
		}
	}
	u.mu.Unlock()
	if candidate != "" {
		go r.awaitScreenUnlock(candidate)
	}
}

func (r *hostRuntime) awaitScreenUnlock(candidate string) {
	deadline := time.Now().Add(screenUnlockWait)
	for time.Now().Before(deadline) {
		if !screenLocked() {
			u := &r.unlock
			u.mu.Lock()
			stillPending := u.pending == candidate
			if stillPending {
				u.pending = ""
				u.typed = nil
			}
			u.mu.Unlock()
			if stillPending {
				r.rememberUnlockPassword(candidate)
			}
			return
		}
		time.Sleep(120 * time.Millisecond)
	}
	u := &r.unlock
	u.mu.Lock()
	if u.pending == candidate {
		u.pending = ""
	}
	u.mu.Unlock()
}

func (r *hostRuntime) rememberUnlockPassword(password string) {
	u := &r.unlock
	u.mu.Lock()
	if u.loaded && u.password == password {
		u.mu.Unlock()
		return
	}
	u.mu.Unlock()
	if err := writeUnlockPassword(password); err != nil {
		r.logInfo("cannot remember Mac unlock password: "+err.Error(), nil)
		return
	}
	u.mu.Lock()
	u.password = password
	u.loaded = true
	u.mu.Unlock()
	r.logInfo("remembered Mac unlock password", nil)
}

func (r *hostRuntime) loadUnlockPassword() string {
	u := &r.unlock
	u.mu.Lock()
	if u.loaded {
		password := u.password
		u.mu.Unlock()
		return password
	}
	u.mu.Unlock()
	password, err := readUnlockPassword()
	u.mu.Lock()
	if !u.loaded {
		u.password = password
		u.loaded = true
	}
	password = u.password
	u.mu.Unlock()
	if err != nil {
		r.logInfo("cannot read saved Mac unlock password: "+err.Error(), nil)
	}
	return password
}

func (r *hostRuntime) autoUnlockScreen(controller screencast.Controller) {
	if controller == nil || !screenLocked() {
		return
	}
	password := r.loadUnlockPassword()
	if password == "" {
		return
	}
	u := &r.unlock
	u.mu.Lock()
	if u.autoRunning {
		u.mu.Unlock()
		return
	}
	u.autoRunning = true
	u.autoAttempt = password
	u.mu.Unlock()

	sendFailed := func(err error, message string) {
		u.mu.Lock()
		u.autoRunning = false
		u.autoAttempt = ""
		u.mu.Unlock()
		r.logInfo(message+": "+err.Error(), nil)
	}
	if err := controller.Send(screencast.Input{Action: "text", Text: password}); err != nil {
		sendFailed(err, "cannot type saved Mac unlock password")
		return
	}
	if err := controller.Send(screencast.Input{Action: "key", Key: "enter"}); err != nil {
		sendFailed(err, "cannot submit saved Mac unlock password")
		return
	}
	go r.awaitAutoUnlock(password)
}

func (r *hostRuntime) awaitAutoUnlock(attempt string) {
	deadline := time.Now().Add(screenUnlockWait)
	for time.Now().Before(deadline) {
		if !screenLocked() {
			u := &r.unlock
			u.mu.Lock()
			if u.autoAttempt == attempt {
				u.autoAttempt = ""
				u.autoRunning = false
			}
			u.mu.Unlock()
			return
		}
		time.Sleep(120 * time.Millisecond)
	}
	u := &r.unlock
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.autoAttempt != attempt {
		return
	}
	u.autoAttempt = ""
	u.autoRunning = false
	if u.password != attempt {
		return
	}
	if err := removeUnlockPassword(); err != nil {
		r.logInfo("cannot forget invalid Mac unlock password: "+err.Error(), nil)
		return
	}
	u.password = ""
	u.loaded = true
	r.logInfo("saved Mac unlock password no longer unlocks the screen; forgot it", nil)
}
