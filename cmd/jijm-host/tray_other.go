//go:build !windows

package main

import (
	"context"

	"jijm/internal/hostcore"
)

func defaultTrayEnabled() bool { return false }

func startHostTray(_ context.Context, _ *hostRuntime, _ hostcore.State, _ context.CancelFunc) func() {
	return func() {}
}
