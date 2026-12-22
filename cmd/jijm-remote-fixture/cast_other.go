//go:build !darwin || ios

package main

import "jijm/internal/remote"

// maybeCastBackend is a no-op off macOS: there is no capture backend.
func maybeCastBackend(b *fixtureBackend, enabled bool) remote.Backend {
	return b
}
