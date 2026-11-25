package app

import "jijm/internal/localstore"

func newLocalSyncStore(svc *localDocsService, boundOnly bool) *localSyncStore {
	return localstore.NewSyncStore(svc, boundOnly)
}

func newClientSyncStore(svc *localDocsService, mgr *remoteHostManager, hostID string) *localSyncStore {
	var before, after func()
	if mgr != nil {
		before, after = mgr.beginApply, mgr.endApply
	}
	return localstore.NewClientSyncStore(svc, hostID, before, after)
}
