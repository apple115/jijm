package app

import "github.com/egoist/mygo"

// powerHooks isolates mygo.Power for unit tests; production leaves hooks nil
// and uses mygo.Power when a desktop window is attached.
type powerHooks struct {
	keepRunning func(reason string) func()
	keepAwake   func(reason string, display bool) func()
	onResume    func(fn func()) func()
	onUnlock    func(fn func()) func()
}

// powerState holds the desktop app's App Nap suppression, idle-sleep
// assertion, and wake/unlock listeners. UI thread only.
type powerState struct {
	hooks          *powerHooks
	started        bool
	releaseRunning func()
	releaseAwake   func()
	unwatchResume  func()
	unwatchUnlock  func()
}

func (a *App) powerHooks() (powerHooks, bool) {
	if a.power.hooks != nil {
		return *a.power.hooks, true
	}
	if a.win == nil || a.post != nil || a.frames != nil {
		return powerHooks{}, false
	}
	return powerHooks{
		keepRunning: mygo.Power.KeepRunning,
		keepAwake:   mygo.Power.KeepAwake,
		onResume:    mygo.Power.OnResume,
		onUnlock:    mygo.Power.OnUnlockScreen,
	}, true
}

// startPower disables App Nap for the desktop session, watches system wake
// and screen unlock events, and acquires an idle-sleep assertion whenever
// active work or mobile serving needs the host online.
func (a *App) startPower() {
	if a.stopping || a.power.started {
		return
	}
	hooks, ok := a.powerHooks()
	if !ok {
		return
	}
	a.power.started = true
	if hooks.keepRunning != nil {
		a.power.releaseRunning = hooks.keepRunning("jijm background services")
	}
	if hooks.onResume != nil {
		a.power.unwatchResume = hooks.onResume(func() {
			a.submit(a.handlePowerResume)
		})
	}
	if hooks.onUnlock != nil {
		a.power.unwatchUnlock = hooks.onUnlock(func() {
			a.submit(a.handlePowerResume)
		})
	}
	a.syncPowerAwake()
}

// stopPower releases all power assertions and wake/unlock listeners.
func (a *App) stopPower() {
	a.power.started = false
	if a.power.releaseAwake != nil {
		a.power.releaseAwake()
		a.power.releaseAwake = nil
	}
	if a.power.releaseRunning != nil {
		a.power.releaseRunning()
		a.power.releaseRunning = nil
	}
	if a.power.unwatchResume != nil {
		a.power.unwatchResume()
		a.power.unwatchResume = nil
	}
	if a.power.unwatchUnlock != nil {
		a.power.unwatchUnlock()
		a.power.unwatchUnlock = nil
	}
}

// needsSystemAwake reports whether any active run, chat turn, or mobile host
// listener requires the Mac to stay awake (with display sleep still allowed).
func (a *App) needsSystemAwake() bool {
	if a.stopping {
		return false
	}
	if a.hasWorkingRun.Load() {
		return true
	}
	if a.mobileHost != nil && a.mobileListening() {
		return true
	}
	for _, c := range a.chats {
		if c.sending || c.flushing || c.orchStarting || c.orchWorking || c.orchActing {
			return true
		}
	}
	return false
}

// syncPowerAwake acquires or releases the idle-sleep assertion to match
// whether active work or mobile serving is running.
func (a *App) syncPowerAwake() {
	if !a.power.started {
		return
	}
	hooks, ok := a.powerHooks()
	if !ok || hooks.keepAwake == nil {
		return
	}
	want := a.needsSystemAwake()
	switch {
	case want && a.power.releaseAwake == nil:
		a.power.releaseAwake = hooks.keepAwake("jijm active tasks", false)
	case !want && a.power.releaseAwake != nil:
		a.power.releaseAwake()
		a.power.releaseAwake = nil
	}
}

// handlePowerResume wakes workflows, refreshes mobile state, and runs an
// immediate reconcile after the Mac wakes or the screen unlocks.
func (a *App) handlePowerResume() {
	if a.stopping || a.runCtx == nil {
		return
	}
	a.workflows.Wake()
	a.mobileWakePublish()
	a.syncPowerAwake()
	ctx := a.runCtx
	a.runAsync(func() {
		a.reconcileTick(ctx)
	})
}
