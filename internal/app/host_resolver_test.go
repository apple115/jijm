package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"jijm/internal/host"
)

func TestHostCanceledProjectLookupReturnsPromptly(t *testing.T) {
	a := New("")
	posted := 0
	a.post = func(func()) { posted++ }
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "local", Path: "/work"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	_, err := a.Host().Git().Repos(ctx, host.ProjectRef{ProjectID: "proj-1"})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("canceled lookup waited %v", elapsed)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if posted != 0 {
		t.Fatalf("posted %d UI callbacks after cancellation", posted)
	}
}
