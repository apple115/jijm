package app

import (
	"testing"
	"time"
)

type engineStartAttempt struct{ resume, handoff string }

func waitAttempt(t *testing.T, attempts <-chan engineStartAttempt) engineStartAttempt {
	t.Helper()
	select {
	case got := <-attempts:
		return got
	case <-time.After(3 * time.Second):
		t.Fatal("the engine was never started")
		return engineStartAttempt{}
	}
}
