package chatengine

import (
	"context"
	"slices"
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

func TestAgyEnvDisablesHTTP2ClientByDefault(t *testing.T) {
	if got := agyEnv([]string{"PATH=/bin"}); !slices.Equal(got, []string{"PATH=/bin", "GODEBUG=http2client=0"}) {
		t.Fatalf("agyEnv without GODEBUG = %q", got)
	}
	if got := agyEnv([]string{"GODEBUG=asyncpreemptoff=1"}); !slices.Equal(got, []string{"GODEBUG=asyncpreemptoff=1,http2client=0"}) {
		t.Fatalf("agyEnv with existing GODEBUG = %q", got)
	}
	if got := agyEnv([]string{"GODEBUG=http2client=1"}); !slices.Equal(got, []string{"GODEBUG=http2client=1"}) {
		t.Fatalf("agyEnv with explicit http2client = %q", got)
	}
}
