package app

import (
	"sync"
	"testing"
	"time"
)

func TestFrameLoopBatchesInOrder(t *testing.T) {
	var mu sync.Mutex
	batches := 0
	f := newFrameLoop(func(fn func()) {
		mu.Lock()
		batches++
		mu.Unlock()
		fn()
	})
	defer f.close()

	var order []int
	for i := 0; i < 50; i++ {
		i := i
		f.post(func() {
			mu.Lock()
			order = append(order, i)
			mu.Unlock()
		})
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		done := len(order) == 50
		mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d callbacks ran", len(order))
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, v := range order {
		if v != i {
			t.Fatalf("order[%d] = %d", i, v)
		}
	}
	if batches > 5 {
		t.Fatalf("batches = %d, want a coalesced few", batches)
	}
}

func TestFrameLoopCloseStopsRunning(t *testing.T) {
	f := newFrameLoop(func(fn func()) { fn() })
	ran := make(chan struct{}, 1)
	f.post(func() { ran <- struct{}{} })
	f.close()
	select {
	case <-ran:
	case <-time.After(100 * time.Millisecond):
	}
	f.post(func() {})
	f.close()
}
