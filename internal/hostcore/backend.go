package hostcore

import (
	"errors"
	"fmt"
	"sync"

	"jijm/internal/blobstore"
	"jijm/internal/core"
	"jijm/internal/localsync"
	"jijm/internal/remote"
)

var ErrLocalDocumentsUnavailable = errors.New("local documents unavailable: this jijm is not the document owner")

var (
	_ remote.SyncPolicyBackend     = (*StoreBackend)(nil)
	_ remote.ConcurrentSyncBackend = (*StoreBackend)(nil)
)

// StoreBackend is the document sync backend. Configure installs the local
// service; engines are one per authenticated device.
type StoreBackend struct {
	configMu          sync.Mutex
	getService        func() core.DocService
	onDocumentChanged func(docID string)
	mu                sync.Mutex
	syncService       core.DocService
	syncWorkspaceID   string
	engines           map[string]*localsync.Engine
	policies          map[string]localsync.Policy
}

func (b *StoreBackend) Configure(getService func() core.DocService, onDocumentChanged func(string)) {
	b.configMu.Lock()
	defer b.configMu.Unlock()
	b.getService = getService
	b.onDocumentChanged = onDocumentChanged
}

func (b *StoreBackend) ResetSync() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.engines = nil
	b.policies = nil
}

func (b *StoreBackend) service() core.DocService {
	b.configMu.Lock()
	defer b.configMu.Unlock()
	if b.getService == nil {
		return nil
	}
	return b.getService()
}

func (b *StoreBackend) serviceAndCallback() (core.DocService, func(string)) {
	b.configMu.Lock()
	defer b.configMu.Unlock()
	var svc core.DocService
	if b.getService != nil {
		svc = b.getService()
	}
	return svc, b.onDocumentChanged
}

func (b *StoreBackend) engineLocked(svc core.DocService, deviceID string) *localsync.Engine {
	workspaceID := svc.WorkspaceID()
	if b.engines == nil || svc != b.syncService || workspaceID != b.syncWorkspaceID {
		b.syncService = svc
		b.syncWorkspaceID = workspaceID
		b.engines = make(map[string]*localsync.Engine)
	}
	engine := b.engines[deviceID]
	if engine == nil {
		store := newSyncStore(svc, true)
		if store == nil {
			return nil
		}
		engine = localsync.New(store, workspaceID, svc.DeviceID())
		engine.SetPolicy(b.policies[deviceID])
		b.engines[deviceID] = engine
	}
	return engine
}

// SetSyncPolicy records the authenticated connection facts the server wants
// enforced for one device's engine. The policy applies from the next batch;
// the engine's pinned peer device is kept.
func (b *StoreBackend) SetSyncPolicy(deviceID string, policy localsync.Policy) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.policies == nil {
		b.policies = make(map[string]localsync.Policy)
	}
	b.policies[deviceID] = policy
	if engine := b.engines[deviceID]; engine != nil {
		engine.SetPolicy(policy)
	}
}

func (b *StoreBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	if deviceID == "" {
		return nil, errors.New("sync: authenticated device id is empty")
	}
	svc := b.service()
	if svc == nil {
		return nil, ErrLocalDocumentsUnavailable
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.syncLocked(svc, deviceID, messages)
}

func (b *StoreBackend) SyncWithPolicy(deviceID string, policy localsync.Policy, messages []localsync.Message) ([]localsync.Message, error) {
	if deviceID == "" {
		return nil, errors.New("sync: authenticated device id is empty")
	}
	svc := b.service()
	if svc == nil {
		return nil, ErrLocalDocumentsUnavailable
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.policies == nil {
		b.policies = make(map[string]localsync.Policy)
	}
	b.policies[deviceID] = policy
	return b.syncLocked(svc, deviceID, messages)
}

func (b *StoreBackend) syncLocked(svc core.DocService, deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	engine := b.engineLocked(svc, deviceID)
	if engine == nil {
		return nil, ErrLocalDocumentsUnavailable
	}
	engine.SetPolicy(b.policies[deviceID])

	out := make([]localsync.Message, 0, len(messages))
	joinTried := false
	for i, msg := range messages {
		replies, err := engine.Handle(msg)
		if err != nil && !joinTried && msg.Type == localsync.TypeHello {
			var mismatch *localsync.WorkspaceError
			if errors.As(err, &mismatch) {
				joinTried = true
				if svc.AdoptWorkspace(mismatch.Remote) == nil {
					engine = b.engineLocked(svc, deviceID)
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
		if err := svc.TouchLocalHost(); err != nil {
			return nil, fmt.Errorf("sync: touch local host: %w", err)
		}
	}
	return out, nil
}

func (b *StoreBackend) BlobCheck(ids []string) ([]string, error) {
	svc := b.service()
	if svc == nil {
		return nil, remote.ErrNotReady
	}
	missing := make([]string, 0, len(ids))
	for _, id := range ids {
		if !remote.ValidBlobID(id) {
			return nil, remote.ErrBlobInvalid
		}
		ok, err := svc.BlobStored(id)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

func (b *StoreBackend) BlobPut(id string, data []byte) error {
	svc, onDocumentChanged := b.serviceAndCallback()
	if svc == nil {
		return remote.ErrNotReady
	}
	if !remote.ValidBlobID(id) {
		return remote.ErrBlobInvalid
	}
	if len(data) == 0 || len(data) > remote.MaxBlobBytes {
		return remote.ErrBlobInvalid
	}
	if blobstore.ID(data) != id {
		return remote.ErrBlobInvalid
	}
	if _, err := svc.PutBlob(data); err != nil {
		if errors.Is(err, blobstore.ErrStorageFull) {
			return remote.ErrStorageFull
		}
		return err
	}
	for _, chatID := range svc.ChatsReferencingBlob(id) {
		if onDocumentChanged != nil {
			onDocumentChanged("chat-" + chatID)
		}
	}
	return nil
}

func (b *StoreBackend) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	svc := b.service()
	if svc == nil {
		return remote.BlobGetResult{}, remote.ErrNotReady
	}
	if !remote.ValidBlobID(id) || offset < 0 || max <= 0 {
		return remote.BlobGetResult{}, remote.ErrBlobInvalid
	}
	if max > remote.MaxBlobGetBytes {
		max = remote.MaxBlobGetBytes
	}
	data, next, eof, err := svc.BlobRange(id, offset, int64(max))
	if errors.Is(err, blobstore.ErrNotFound) {
		return remote.BlobGetResult{}, remote.ErrUnknownBlob
	}
	if err != nil {
		return remote.BlobGetResult{}, err
	}
	return remote.BlobGetResult{Data: data, Next: next, EOF: eof}, nil
}

func (b *StoreBackend) WorkspaceIdentity() (string, string, string) {
	svc := b.service()
	if svc == nil {
		return "", "", ""
	}
	return svc.WorkspaceID(), svc.DeviceID(), core.LocalDocsHostKind()
}
