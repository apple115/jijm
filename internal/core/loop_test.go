package core

import (
	"testing"
	"time"
)

func TestLoopRunsPostedCallbacksInOrder(t *testing.T) {
	loop := NewLoop(16)
	go loop.Run()
	got := make(chan int, 100)
	for i := 0; i < 100; i++ {
		i := i
		loop.Post(func() { got <- i })
	}
	for want := 0; want < 100; want++ {
		select {
		case v := <-got:
			if v != want {
				t.Fatalf("callback %d ran as %d", want, v)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("callback %d never ran", want)
		}
	}
	loop.Stop()
}

func TestLoopStopWaitsForTheCallbackInFlight(t *testing.T) {
	loop := NewLoop(4)
	go loop.Run()
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	loop.Post(func() {
		close(started)
		<-release
		close(finished)
	})
	<-started
	stopped := make(chan struct{})
	go func() {
		loop.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("Stop returned before the callback in flight finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-finished
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return after the callback finished")
	}
}

func TestLoopPostAfterStopRunsInline(t *testing.T) {
	loop := NewLoop(4)
	go loop.Run()
	loop.Stop()
	ran := false
	loop.Post(func() { ran = true })
	if !ran {
		t.Fatal("a post after Stop did not run inline")
	}
}

func TestLoopStopWithoutRunReturns(t *testing.T) {
	NewLoop(1).Stop()
}

func TestLoopEnqueueFromOwnerAndAfterStop(t *testing.T) {
	loop := NewLoop(1)
	defer loop.Stop()
	second := make(chan struct{})
	loop.Enqueue(func() {
		loop.Enqueue(func() {})
		loop.Enqueue(func() { close(second) })
	})
	go loop.Run()
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("a callback posting more work blocked the owner")
	}
	loop.Stop()
	if loop.Enqueue(func() { t.Error("a callback ran after shutdown") }) {
		t.Fatal("the stopped loop accepted a callback")
	}
}
