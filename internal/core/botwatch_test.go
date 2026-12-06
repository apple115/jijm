package core

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRegisterBotWatchConcurrentWriters(t *testing.T) {
	for round := 0; round < 20; round++ {
		root := t.TempDir()
		const n = 50
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make(chan error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, err := RegisterBotWatch(root, "p1", "p1", fmt.Sprintf("chat%03d", i), time.Now(), 1000)
				errs <- err
			}(i)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		watches, err := LoadBotWatches(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(watches) != n {
			t.Fatalf("round %d: %d watches, want %d", round, len(watches), n)
		}
	}
}
