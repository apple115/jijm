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
		engine = a.newHostSyncEngine(a.localDocs.WorkspaceID())
		if a.syncHost.engines == nil {
			a.syncHost.engines = make(map[string]*localsync.Engine)
		}
		a.syncHost.engines[deviceID] = engine
	}

	out := make([]localsync.Message, 0, len(messages))
	joinTried := false
	for i, msg := range messages {
		replies, err := engine.Handle(msg)
		if err != nil && !joinTried && msg.Type == localsync.TypeHello {
			var mismatch *localsync.WorkspaceError
			if errors.As(err, &mismatch) {
				joinTried = true
				// An empty host joins the peer's workspace instead of
				// refusing; a non-empty or already-joined host keeps the
				// typed mismatch (spec 7.2). The retry runs on the engine this
				// device now owns, rebuilt for the adopted workspace id.
				if joined, joinErr := a.adoptWorkspaceLocked(deviceID, mismatch.Remote); joinErr == nil && joined {
					engine = a.syncHost.engines[deviceID]
					replies, err = engine.Handle(msg)
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("sync message %d (%s): %w", i, msg.Type, err)
		}
		out = append(out, replies...)
	}
	if len(messages) > 0 {
		// A connected device that syncs is alive. The touch coalesces: the
		// phone sends one batch per document, so a write per batch would put
		// one host.upsert per document in the workspace op log.
		if err := a.touchLocalHost(); err != nil {
			return nil, fmt.Errorf("sync: touch local host: %w", err)
		}
	}
	return out, nil
}

// newHostSyncEngine builds the engine this host runs for one authenticated
// device. Its store is bound-only: the host announces and serves only chats
// bound to itself, never another host's documents (spec 5, 8.4).
func (a *App) newHostSyncEngine(workspaceID string) *localsync.Engine {
	return localsync.New(newLocalSyncStore(a.localDocs, true), workspaceID, a.localDocs.DeviceID())
}

// adoptWorkspaceLocked joins this empty host to the peer's workspace. The
// replacement engine is built before the document changes, so a failed join
// leaves both the workspace and the live engine untouched; on success the
// device's cached engine is swapped in one step.
func (a *App) adoptWorkspaceLocked(deviceID, peerID string) (bool, error) {
	can, err := a.localDocs.CanAdoptWorkspace(peerID)
	if err != nil || !can {
		return false, err
	}
	engine := a.newHostSyncEngine(peerID)
	if err := a.localDocs.AdoptWorkspace(peerID); err != nil {
		return false, err
	}
	a.syncHost.engines[deviceID] = engine
	return true, nil
}

// touchLocalHost records this host's name, kind and last-seen time when the
// coalescing window allows it. A device connecting is evidence the host is
// alive, but one round syncs many documents; the service writes at most one
// row per localHostTouchEvery. The open path calls RefreshLocalHost instead.
func (a *App) touchLocalHost() error {
	if a.localDocs == nil {
		return nil
	}
	return a.localDocs.TouchLocalHost()
}
