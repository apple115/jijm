package app

import (
	"jijm/internal/localsync"
	"jijm/internal/mobilehost"
)

var errLocalDocumentsUnavailable = mobilehost.ErrLocalDocumentsUnavailable

func (a *App) hostBackend() *mobilehost.StoreBackend {
	a.syncHost.Configure(func() *localDocsService { return a.localDocs }, a.onLocalDocumentChanged)
	return &a.syncHost
}

func (a *App) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	return a.hostBackend().Sync(deviceID, messages)
}
