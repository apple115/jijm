package hostcore

import (
	"errors"
	"fmt"
	"sync"

	"jijm/internal/blobstore"
	"jijm/internal/core"
	"jijm/internal/localsync"
	"jijm/internal/model"
)

var ErrLocalDocumentsUnavailable = errors.New("local documents unavailable: this jijm is not the document owner")

var (
	_ core.SyncPolicyBackend     = (*StoreBackend)(nil)
	_ core.ConcurrentSyncBackend = (*StoreBackend)(nil)
)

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

func syncEngineKey(deviceID string, policy localsync.Policy) string {
	if policy.PeerDoc == "" {
		return deviceID
	}
	return deviceID + "\x00" + policy.PeerDoc
}

func (b *StoreBackend) engineLocked(svc core.DocService, key string, policy localsync.Policy) *localsync.Engine {
	workspaceID := svc.WorkspaceID()
	if b.engines == nil || svc != b.syncService || workspaceID != b.syncWorkspaceID {
		b.syncService = svc
		b.syncWorkspaceID = workspaceID
		b.engines = make(map[string]*localsync.Engine)
	}
	engine := b.engines[key]
	if engine == nil {
		store := newSyncStore(svc, true)
		if store == nil {
			return nil
		}
		engine = localsync.New(store, workspaceID, svc.DeviceID())
		engine.SetPolicy(policy)
		b.engines[key] = engine
	}
	return engine
}

func (b *StoreBackend) SetSyncPolicy(deviceID string, policy localsync.Policy) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.policies == nil {
		b.policies = make(map[string]localsync.Policy)
	}
	b.policies[deviceID] = policy
	if engine := b.engines[syncEngineKey(deviceID, policy)]; engine != nil {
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
	policy := b.policies[deviceID]
	engine := b.engineLocked(svc, syncEngineKey(deviceID, policy), policy)
	if engine == nil {
		return nil, ErrLocalDocumentsUnavailable
	}
	out := make([]localsync.Message, 0, len(messages))
	joinTried := false
	for i, msg := range messages {
		if err := b.maybeTouchLocalHostBeforeSync(svc, msg); err != nil {
			return nil, fmt.Errorf("sync: touch local host: %w", err)
		}
		b.applySyncPolicy(svc, engine, deviceID, msg)
		replies, err := engine.Handle(msg)
		if err != nil && !joinTried && msg.Type == localsync.TypeHello {
			var mismatch *localsync.WorkspaceError
			if errors.As(err, &mismatch) {
				joinTried = true
				if svc.AdoptWorkspace(mismatch.Remote) == nil {
					policy = b.policies[deviceID]
					engine = b.engineLocked(svc, syncEngineKey(deviceID, policy), policy)
					b.applySyncPolicy(svc, engine, deviceID, msg)
					replies, err = engine.Handle(msg)
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("sync message %d (%s): %w", i, msg.Type, err)
		}
		out = append(out, replies...)
	}
	return out, nil
}

func (b *StoreBackend) maybeTouchLocalHostBeforeSync(svc core.DocService, msg localsync.Message) error {
	switch msg.Type {
	case localsync.TypePull:
		return svc.TouchLocalHost()
	case localsync.TypeHello:
		var hello localsync.Hello
		if err := msg.Decode(&hello); err != nil || hello.WorkspaceID != svc.WorkspaceID() {
			return nil
		}
		return svc.TouchLocalHost()
	default:
		return nil
	}
}

// applySyncPolicy refreshes the engine policy for one message. A paired
// host link relays ops authored by other devices (full-mesh replication:
// a host forwards phone-authored ops it received to the other hosts), so
// the engine trusts pushes once the bound peer — or the device announcing
// itself in this message's hello — is a known workspace host. One paired
// credential may be shared by a host relay and a phone (both present the
// same authenticated device id with different hello identities); the
// host identity wins the peer binding. End devices stay author-bound.
func (b *StoreBackend) applySyncPolicy(svc core.DocService, engine *localsync.Engine, deviceID string, msg localsync.Message) {
	policy := b.policies[deviceID]
	policy.PeerHost = ""
	if engine != nil {
		checker, isHost := svc.(interface{ IsWorkspaceHost(string) bool })
		if isHost && checker.IsWorkspaceHost(engine.PeerDevice()) {
			policy.Trusted = true
		}
		if msg.Type == localsync.TypeHello {
			var hello localsync.Hello
			if err := msg.Decode(&hello); err == nil && hello.DeviceID != "" {
				if isHost && checker.IsWorkspaceHost(hello.DeviceID) {
					policy.Trusted = true
					policy.PeerHost = hello.DeviceID
				}
			}
		}
	}
	engine.SetPolicy(policy)
}

func (b *StoreBackend) BlobCheck(ids []string) ([]string, error) {
	svc := b.service()
	if svc == nil {
		return nil, model.ErrNotReady
	}
	missing := make([]string, 0, len(ids))
	for _, id := range ids {
		if !core.ValidBlobID(id) {
			return nil, model.ErrBlobInvalid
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
		return model.ErrNotReady
	}
	if !core.ValidBlobID(id) {
		return model.ErrBlobInvalid
	}
	if len(data) == 0 || len(data) > model.MaxBlobBytes {
		return model.ErrBlobInvalid
	}
	if blobstore.ID(data) != id {
		return model.ErrBlobInvalid
	}
	if _, err := svc.PutBlob(data); err != nil {
		if errors.Is(err, blobstore.ErrStorageFull) {
			return model.ErrStorageFull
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

func (b *StoreBackend) BlobGet(id string, offset int64, max int) (model.BlobGetResult, error) {
	svc := b.service()
	if svc == nil {
		return model.BlobGetResult{}, model.ErrNotReady
	}
	if !core.ValidBlobID(id) || offset < 0 || max <= 0 {
		return model.BlobGetResult{}, model.ErrBlobInvalid
	}
	if max > model.MaxBlobGetBytes {
		max = model.MaxBlobGetBytes
	}
	data, next, eof, err := svc.BlobRange(id, offset, int64(max))
	if errors.Is(err, blobstore.ErrNotFound) {
		return model.BlobGetResult{}, model.ErrUnknownBlob
	}
	if err != nil {
		return model.BlobGetResult{}, err
	}
	return model.BlobGetResult{Data: data, Next: next, EOF: eof}, nil
}

func (b *StoreBackend) WorkspaceIdentity() (string, string, string) {
	svc := b.service()
	if svc == nil {
		return "", "", ""
	}
	return svc.WorkspaceID(), svc.DeviceID(), core.LocalDocsHostKind()
}
