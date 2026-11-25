package app

import (
	"context"

	"jijm/internal/localsync"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

type remoteSyncSession struct {
	client *remote.Client
	inner  *mobilehost.SyncSession
}

func newRemoteSyncSession(_ *remoteHostManager, client *remote.Client, engine *localsync.Engine, store *localSyncStore) *remoteSyncSession {
	return &remoteSyncSession{client: client, inner: mobilehost.NewSyncSession(client, engine, store)}
}

func (s *remoteSyncSession) session() *mobilehost.SyncSession {
	if s.inner == nil {
		s.inner = mobilehost.NewSyncSession(s.client, nil, nil)
	}
	return s.inner
}

func (s *remoteSyncSession) call(ctx context.Context, messages []localsync.Message) ([]localsync.Message, error) {
	return s.session().Call(ctx, messages)
}

func (s *remoteSyncSession) run(ctx context.Context) (int, error) {
	return s.session().Run(ctx)
}

func chunkRemoteSyncMessages(messages []localsync.Message) ([]localsync.Message, error) {
	return mobilehost.ChunkSyncMessages(messages)
}

func (a *App) WorkspaceIdentity() (workspaceID, hostID, hostKind string) {
	return a.hostBackend().WorkspaceIdentity()
}
