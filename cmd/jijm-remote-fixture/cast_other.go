//go:build !darwin || ios

package main

import "jijm/internal/remote"

func maybeCastBackend(b *fixtureBackend, enabled bool) remote.Backend {
	return b
}
