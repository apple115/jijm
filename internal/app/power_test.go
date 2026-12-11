package app

import (
	"context"
	"testing"
)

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
