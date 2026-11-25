package chatengine

import (
	"context"
	"testing"
	"time"
)

func TestProcessDropsEventsAfterExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p, err := startProcess(ctx, Codex, fixtureCLI(t, "exit 0"), nil, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	go p.run(func([]byte) {}, func(error) {})
	for range p.Events() {
	}
	for range 32 {
		p.emit(Event{Kind: ModelList})
	}
}
