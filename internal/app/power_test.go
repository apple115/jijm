package app

import (
	"context"
	"testing"
)

func TestPowerLifecycleAndAwakeTransitions(t *testing.T) {
	var (
		runningCalls    int
		runningReleased int
		awakeCalls      int
		awakeReleased   int
		lastAwakeReason string
		lastAwakeDisp   bool
		resumeUnwatched int
		unlockUnwatched int
		resumeFn        func()
		unlockFn        func()
	)

	a := New("")
	a.post = func(fn func()) { fn() }
	a.power.hooks = &powerHooks{
		keepRunning: func(reason string) func() {
			runningCalls++
			return func() { runningReleased++ }
		},
		keepAwake: func(reason string, display bool) func() {
			awakeCalls++
			lastAwakeReason = reason
			lastAwakeDisp = display
			return func() { awakeReleased++ }
		},
		onResume: func(fn func()) func() {
			resumeFn = fn
			return func() { resumeUnwatched++ }
		},
		onUnlock: func(fn func()) func() {
			unlockFn = fn
			return func() { unlockUnwatched++ }
		},
	}

	a.startPower()
	if runningCalls != 1 {
		t.Fatalf("keepRunning calls = %d, want 1", runningCalls)
	}
	if awakeCalls != 0 {
		t.Fatalf("keepAwake calls while idle = %d, want 0", awakeCalls)
	}
	if resumeFn == nil || unlockFn == nil {
		t.Fatalf("expected resume and unlock callbacks to be registered")
	}

	// Working run acquires KeepAwake with display=false.
	a.hasWorkingRun.Store(true)
	a.syncPowerAwake()
	if awakeCalls != 1 || awakeReleased != 0 {
		t.Fatalf("keepAwake calls=%d released=%d, want 1/0", awakeCalls, awakeReleased)
	}
	if lastAwakeDisp {
		t.Fatalf("keepAwake display = true, want false so display can still sleep")
	}
	if lastAwakeReason == "" {
		t.Fatalf("expected non-empty keepAwake reason")
	}

	// Repeated sync while still active does not re-acquire.
	a.syncPowerAwake()
	if awakeCalls != 1 {
		t.Fatalf("keepAwake calls on steady active state = %d, want 1", awakeCalls)
	}

	// Active chat keeps system awake even after working run finishes.
	c := &chatState{orchWorking: true}
	a.chats = []*chatState{c}
	a.hasWorkingRun.Store(false)
	a.syncPowerAwake()
	if awakeReleased != 0 {
		t.Fatalf("keepAwake released while chat working = %d, want 0", awakeReleased)
	}

	// Becoming idle releases KeepAwake.
	c.orchWorking = false
	a.syncPowerAwake()
	if awakeReleased != 1 {
		t.Fatalf("keepAwake released when idle = %d, want 1", awakeReleased)
	}

	// Becoming active again acquires a fresh assertion, released on stopPower.
	c.sending = true
	a.syncPowerAwake()
	if awakeCalls != 2 {
		t.Fatalf("keepAwake calls on second active period = %d, want 2", awakeCalls)
	}

	a.stopPower()
	if runningReleased != 1 || awakeReleased != 2 || resumeUnwatched != 1 || unlockUnwatched != 1 {
		t.Fatalf("stopPower cleanup counts = running:%d awake:%d resume:%d unlock:%d, want 1/2/1/1",
			runningReleased, awakeReleased, resumeUnwatched, unlockUnwatched)
	}
}

func TestPowerResumeTriggersAsyncReconcile(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		resumeFn   func()
		asyncCount int
		postCount  int
	)

	a := New("")
	a.runCtx = ctx
	a.post = func(fn func()) {
		postCount++
		fn()
	}
	a.async = func(fn func()) {
		asyncCount++
		fn()
	}
	a.power.hooks = &powerHooks{
		onResume: func(fn func()) func() {
			resumeFn = fn
			return func() {}
		},
	}

	a.startPower()
	if resumeFn == nil {
		t.Fatalf("expected onResume callback")
	}

	resumeFn()
	if postCount == 0 || asyncCount != 1 {
		t.Fatalf("postCount=%d asyncCount=%d, want >0 and 1", postCount, asyncCount)
	}

	// Once stopping, resume callbacks must not schedule new work.
	a.stopping = true
	resumeFn()
	if asyncCount != 1 {
		t.Fatalf("asyncCount after stopping = %d, want 1", asyncCount)
	}
}
