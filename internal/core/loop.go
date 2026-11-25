package core

import (
	"sync"
	"sync/atomic"
)

type Loop struct {
	mu       sync.Mutex
	queue    []func()
	wake     chan struct{}
	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
	started  atomic.Bool
}

func NewLoop(capacity int) *Loop {
	return &Loop{
		queue: make([]func(), 0, capacity),
		wake:  make(chan struct{}, 1),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
}

func (l *Loop) Enqueue(fn func()) bool {
	if l == nil || fn == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case <-l.stop:
		return false
	default:
	}
	l.queue = append(l.queue, fn)
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return true
}

func (l *Loop) Post(fn func()) {
	if fn != nil && !l.Enqueue(fn) {
		fn()
	}
}

func (l *Loop) Run() {
	if !l.started.CompareAndSwap(false, true) {
		return
	}
	defer close(l.done)
	for {
		select {
		case <-l.stop:
			return
		case <-l.wake:
		}
		l.mu.Lock()
		batch := l.queue
		l.queue = nil
		l.mu.Unlock()
		for _, fn := range batch {
			select {
			case <-l.stop:
				return
			default:
				fn()
			}
		}
	}
}

func (l *Loop) Stop() {
	if l == nil {
		return
	}
	l.stopOnce.Do(func() {
		l.mu.Lock()
		close(l.stop)
		l.queue = nil
		l.mu.Unlock()
	})
	if l.started.Load() {
		<-l.done
	}
}
