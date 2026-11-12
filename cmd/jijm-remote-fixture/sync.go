package main

import (
	"errors"

	"jijm/internal/localsync"
)

// errFixtureSyncUnsupported keeps the fixture honest: it serves the live
// projection, not the document layer. The fixture's pairing links carry no
// workspace identity, so a current phone skips sync and never calls this;
// the method exists because remote.Backend requires it.
var errFixtureSyncUnsupported = errors.New("jijm-remote-fixture: document sync is not served by this fixture")

// Sync satisfies remote.Backend without pretending to hold documents.
func (b *fixtureBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	return nil, errFixtureSyncUnsupported
}
