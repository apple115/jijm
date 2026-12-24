package main

import (
	"errors"

	"jijm/internal/localsync"
)

var errFixtureSyncUnsupported = errors.New("jijm-remote-fixture: document sync is not served by this fixture")

func (b *fixtureBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	return nil, errFixtureSyncUnsupported
}
