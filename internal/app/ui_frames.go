package app

import (
	"sync"
	"time"
)

const uiFrameInterval = 16 * time.Millisecond

type frameLoop struct {
	mu    sync.Mutex
	queue []func()
	wake  chan struct{}
	stop  chan struct{}
	done  chan struct{}
	run   func(func())
}

func newFrameLoop(run func(func())) *frameLoop {
	f := &frameLoop{
		wake: make(chan struct{}, 1),
		stop: make(chan struct{}),
		done: make(chan struct{}),
		run:  run,
	}
	go f.loop()
	return f
}

// setRun swaps the flush target, e.g. from a destroyed window's Update to
// mygo.RunOnMain while no window exists, and back on re-attach. The loop
// goroutine itself is reused for the app's lifetime, so swapping never
// needs to close it from inside a flush batch.
func (f *frameLoop) setRun(run func(func())) {
	if f == nil || run == nil {
		return
	}
	f.mu.Lock()
	f.run = run
	f.mu.Unlock()
}

func (f *frameLoop) post(fn func()) {
	if f == nil || fn == nil {
		return
	}
	f.mu.Lock()
	f.queue = append(f.queue, fn)
	f.mu.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *frameLoop) loop() {
	defer close(f.done)
	for {
		select {
		case <-f.stop:
			return
		case <-f.wake:
		}
		timer := time.NewTimer(uiFrameInterval)
		select {
		case <-f.stop:
			timer.Stop()
			return
		case <-timer.C:
		}
		f.flush()
	}
}

func (f *frameLoop) flush() {
	f.mu.Lock()
	if len(f.queue) == 0 {
		f.mu.Unlock()
		return
	}
	batch := f.queue
	f.queue = nil
	run := f.run
	f.mu.Unlock()
	run(func() {
		for _, fn := range batch {
			fn()
		}
	})
}

func (f *frameLoop) close() {
	if f == nil {
		return
	}
	select {
	case <-f.stop:
	default:
		close(f.stop)
	}
	<-f.done
}
