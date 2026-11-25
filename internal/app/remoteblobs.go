package app

import (
	"context"

	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

type remoteBlobTransfer struct {
	inner *mobilehost.BlobTransfer
}

func newRemoteBlobTransfer(svc *localDocsService, hostID string) *remoteBlobTransfer {
	return &remoteBlobTransfer{inner: mobilehost.NewBlobTransfer(svc, hostID)}
}

func (b *remoteBlobTransfer) runEventPump(ctx context.Context, client *remote.Client) {
	b.inner.RunEventPump(ctx, client)
}

func (b *remoteBlobTransfer) runPass(ctx context.Context, client *remote.Client) {
	b.inner.RunPass(ctx, client)
}

func (b *remoteBlobTransfer) lastError() error {
	return b.inner.LastError()
}
