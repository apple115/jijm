package app

import "github.com/egoist/mygo"

type powerHooks struct {
	keepRunning func(reason string) func()
	keepAwake   func(reason string, display bool) func()
	onResume    func(fn func()) func()
	onUnlock    func(fn func()) func()
}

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

func (a *App) needsSystemAwake() bool {
	if a.stopping {
		return false
	}
	if a.hasWorkingRun.Load() {
		return true
	}
	if a.mobileListening() {
		return true
	}
	for _, c := range a.chats {
		if c.sending {
			return true
		}
	}
	return false
}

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

func (a *App) handlePowerResume() {
	if a.stopping || a.runCtx == nil {
		return
	}
	a.syncPowerAwake()
	ctx := a.runCtx
	a.runAsync(func() {
		a.reconcileTick(ctx)
	})
}
