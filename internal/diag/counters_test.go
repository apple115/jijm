package diag

import (
	"sync"
	"testing"
)

func TestRegistryIncAddSnapshot(t *testing.T) {
	reg := NewRegistry()
	reg.Inc(CounterTurnsStarted)
	reg.Add(CounterSyncBatches, 3)
	reg.Add("", 100)
	reg.Add(CounterBlobPuts, 0)

	snapshot := reg.Snapshot()
	if snapshot[CounterTurnsStarted] != 1 {
		t.Fatalf("turns started = %d, want 1", snapshot[CounterTurnsStarted])
	}
	if snapshot[CounterSyncBatches] != 3 {
		t.Fatalf("sync batches = %d, want 3", snapshot[CounterSyncBatches])
	}
	if len(snapshot) != 2 {
		t.Fatalf("snapshot = %#v, want two counters", snapshot)
	}

	snapshot[CounterTurnsStarted] = 99
	if again := reg.Snapshot(); again[CounterTurnsStarted] != 1 {
		t.Fatalf("Snapshot did not copy counters: %#v", again)
	}
}

func TestRegistryConcurrentAdds(t *testing.T) {
	reg := NewRegistry()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				reg.Inc(CounterTurnsDone)
			}
		}()
	}
	wg.Wait()
	if got := reg.Snapshot()[CounterTurnsDone]; got != 1600 {
		t.Fatalf("turns done = %d, want 1600", got)
	}
}

func TestNilRegistryIsEmpty(t *testing.T) {
	var reg *Registry
	reg.Inc(CounterTurnsStarted)
	reg.Add(CounterTurnsStarted, 1)
	if snapshot := reg.Snapshot(); len(snapshot) != 0 {
		t.Fatalf("nil registry snapshot = %#v", snapshot)
	}
}
