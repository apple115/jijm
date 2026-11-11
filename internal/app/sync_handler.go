package app

import (
	"errors"
	"fmt"
	"sync"

	"jijm/internal/localsync"
)

// errLocalDocumentsUnavailable is the sync method's answer when this process
// never opened the document layer (usually because another jijm owns the
// docs directory). It is a clear, typed failure instead of a nil dereference.
var errLocalDocumentsUnavailable = errors.New("local documents unavailable: this jijm is not the document owner")

// syncHostState keeps one sync engine per authenticated phone. The device id
// is the key because each connection carries its own reassembler and tracked
// document set; the store and workspace are shared and already thread-safe.
type syncHostState struct {
	mu      sync.Mutex
	engines map[string]*localsync.Engine
}

// Sync handles one batch of sync protocol messages from an authenticated
// device and returns the messages to send back. It runs on the UI thread via
// the remote server's callUI, like the other Backend calls: the engine map
// and the document projection stay single-threaded, and a batch is in-memory
// protocol work plus document writes, not a long file read. The mutex is a
// second guard for tests and any future background caller; localsync.Engine
// is not safe for concurrent use.
func (a *App) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	if deviceID == "" {
		return nil, errors.New("sync: authenticated device id is empty")
	}
	if a.localDocs == nil {
		return nil, errLocalDocumentsUnavailable
	}
	a.syncHost.mu.Lock()
	defer a.syncHost.mu.Unlock()

	engine := a.syncHost.engines[deviceID]
	if engine == nil {
		// The engine is this host's peer state: its constructor identity is
		// this device's workspace and device id, while the map key is the
		// authenticated phone. That phone's own id travels in sync.hello.
		engine = localsync.New(newLocalSyncStore(a.localDocs), a.localDocs.WorkspaceID(), a.localDocs.DeviceID())
		if a.syncHost.engines == nil {
			a.syncHost.engines = make(map[string]*localsync.Engine)
		}
		a.syncHost.engines[deviceID] = engine
	}

	out := make([]localsync.Message, 0, len(messages))
	for i, msg := range messages {
		replies, err := engine.Handle(msg)
		if err != nil {
			return nil, fmt.Errorf("sync message %d (%s): %w", i, msg.Type, err)
		}
		out = append(out, replies...)
	}
	if len(messages) > 0 {
		// A connected device that syncs is alive; keep the workspace host row
		// current so the phone's host list and last-seen stay honest.
		if err := a.refreshLocalHost(); err != nil {
			return nil, fmt.Errorf("sync: refresh local host: %w", err)
		}
	}
	return out, nil
}

// refreshLocalHost records this host's name, kind and last-seen time. The
// document service also calls it on open; the sync path calls it because a
// device connecting is evidence the host is alive.
func (a *App) refreshLocalHost() error {
	if a.localDocs == nil {
		return nil
	}
	return a.localDocs.RefreshLocalHost()
}
