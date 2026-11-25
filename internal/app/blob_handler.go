package app

import "jijm/internal/remote"

type blobWantedPusher interface {
	PushBlobWanted(deviceID string, ids []string)
}

func (a *App) BlobCheck(ids []string) ([]string, error) {
	return a.hostBackend().BlobCheck(ids)
}

func (a *App) BlobPut(id string, data []byte) error {
	return a.hostBackend().BlobPut(id, data)
}

func (a *App) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	return a.hostBackend().BlobGet(id, offset, max)
}

func (a *App) announceBlobWanted(deviceID string, ids []string) {
	if len(ids) == 0 || a.mobileHost.Server == nil {
		return
	}
	if pusher, ok := a.mobileHost.Server.(blobWantedPusher); ok {
		pusher.PushBlobWanted(deviceID, ids)
	}
}
