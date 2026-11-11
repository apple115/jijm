package app

import (
	"errors"

	"jijm/internal/blobstore"
	"jijm/internal/remote"
)

// The host side of the blob transfer methods (spec 8.2/8.4). A phone that
// wrote an offline item uploads its pictures here before the executor can run
// the row; a client that lost its local copy pages them back with blob.get.
// Every method runs on the UI thread through the remote server's callUI, like
// the other Backend calls, and reads only the durable store below it.
//
// A blob id is the SHA-256 of its bytes. Nothing but a 64-character lowercase
// hex id reaches the store, so a request can never name a path outside it.

// blobWantedPusher is the live listener's event fan-out. It is optional so
// the executor does not depend on remote.Server, and a test fake can record
// the events instead.
type blobWantedPusher interface {
	PushBlobWanted(deviceID string, ids []string)
}

// BlobCheck reports which requested ids the durable store lacks. The ids
// arrive already validated by the server; the guard here keeps a direct
// caller honest.
func (a *App) BlobCheck(ids []string) ([]string, error) {
	if a.localDocs == nil {
		return nil, remote.ErrNotReady
	}
	missing := make([]string, 0, len(ids))
	for _, id := range ids {
		if !remote.ValidBlobID(id) {
			return nil, remote.ErrBlobInvalid
		}
		ok, err := a.localDocs.blobStored(id)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// BlobPut stores one complete attachment after the server assembled its
// chunks. The bytes must hash to id; the store writes atomically and dedupes
// by content address. A full store maps to ErrStorageFull. When the bytes
// land, every chat whose rows name them is rescanned, so an item parked in
// waiting_blob can run without waiting for another document change.
func (a *App) BlobPut(id string, data []byte) error {
	if a.localDocs == nil {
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
	if _, err := a.localDocs.putBlob(data); err != nil {
		if errors.Is(err, blobstore.ErrStorageFull) {
			return remote.ErrStorageFull
		}
		return err
	}
	// The store is content-addressed, so a repeated upload is free and still
	// worth rescanning: a phone may retry a put whose ack it lost while the
	// waiting item is still parked.
	for _, chatID := range a.localDocs.chatsReferencingBlob(id) {
		a.onLocalDocumentChanged("chat-" + chatID)
	}
	return nil
}

// BlobGet returns one stateless page of an attachment. offset is a byte
// position; max is clamped to MaxBlobGetBytes so the base64 response fits one
// encrypted frame. No server-side transfer state is kept: a client resumes by
// asking again with Next, and a fresh connection pages from any offset.
func (a *App) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	if a.localDocs == nil {
		return remote.BlobGetResult{}, remote.ErrNotReady
	}
	if !remote.ValidBlobID(id) || offset < 0 || max <= 0 {
		return remote.BlobGetResult{}, remote.ErrBlobInvalid
	}
	if max > remote.MaxBlobGetBytes {
		max = remote.MaxBlobGetBytes
	}
	data, next, eof, err := a.localDocs.blobRange(id, offset, int64(max))
	if errors.Is(err, blobstore.ErrNotFound) {
		return remote.BlobGetResult{}, remote.ErrUnknownBlob
	}
	if err != nil {
		return remote.BlobGetResult{}, err
	}
	return remote.BlobGetResult{Data: data, Next: next, EOF: eof}, nil
}

// announceBlobWanted tells the author's connected device which attachment
// ids the host needs (spec 9). An empty or non-remote App has no listener and
// emits nothing; older listeners and clients that do not know the event are
// unaffected.
func (a *App) announceBlobWanted(deviceID string, ids []string) {
	if len(ids) == 0 || a.mobileServer == nil {
		return
	}
	if pusher, ok := a.mobileServer.(blobWantedPusher); ok {
		pusher.PushBlobWanted(deviceID, ids)
	}
}
