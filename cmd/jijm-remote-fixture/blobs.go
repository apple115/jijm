package main

import (
	"sync"

	"jijm/internal/remote"
)

// The fixture has no document store, but remote.Backend includes the blob
// transfer methods. A process-wide in-memory map lets the smoke client upload
// bytes and read them back exactly like the desktop, without adding a second
// storage layer to the fake. There is one fixture per process, so a package
// global is enough and keeps fixtureBackend itself untouched.
var fixtureBlobs = struct {
	mu sync.Mutex
	m  map[string][]byte
}{m: make(map[string][]byte)}

// BlobCheck reports the requested ids this fixture does not hold.
func (b *fixtureBackend) BlobCheck(ids []string) ([]string, error) {
	fixtureBlobs.mu.Lock()
	defer fixtureBlobs.mu.Unlock()
	var missing []string
	for _, id := range ids {
		if _, ok := fixtureBlobs.m[id]; !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// BlobPut stores one assembled blob in memory.
func (b *fixtureBackend) BlobPut(id string, data []byte) error {
	fixtureBlobs.mu.Lock()
	defer fixtureBlobs.mu.Unlock()
	fixtureBlobs.m[id] = append([]byte(nil), data...)
	return nil
}

// BlobGet serves one page of an uploaded blob.
func (b *fixtureBackend) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	fixtureBlobs.mu.Lock()
	data, ok := fixtureBlobs.m[id]
	fixtureBlobs.mu.Unlock()
	if !ok {
		return remote.BlobGetResult{}, remote.ErrUnknownBlob
	}
	if offset < 0 {
		offset = 0
	}
	if offset > int64(len(data)) {
		offset = int64(len(data))
	}
	end := offset + int64(max)
	if end > int64(len(data)) {
		end = int64(len(data))
	}
	return remote.BlobGetResult{
		Data: append([]byte(nil), data[offset:end]...),
		Next: end,
		EOF:  end >= int64(len(data)),
	}, nil
}
