package app

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/remote"
)

// TestOutboxSendsImagesAsBlobRefs covers the independent transfer path: a
// picture larger than the old inline frame budget uploads through blob.put,
// then chat.send carries only its content address. Older hosts still receive
// the legacy inline form reconstructed from the local blob store.
func TestOutboxSendsImagesAsBlobRefs(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()
	waitFor(t, "the host to advertise blob-backed chat images", 10*time.Second, func() bool {
		return link.SupportsChatBlobImages()
	})
	var budget int
	f.ui.do(t, func() { budget = f.app.draftImageBudget(f.app.active()) })
	if budget != maxImagesBytes {
		t.Fatalf("blob-capable composer budget = %d, want %d", budget, maxImagesBytes)
	}

	data := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0xab}, 900<<10)...)
	id, err := f.clientSvc.PutBlob(data)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	entry := projectionOutboxEntry{
		ID:     "outbox-blob",
		ChatID: f.chatID,
		Text:   "look at this",
		Images: []projectionImage{{BlobID: id, Name: "big.png", MediaType: "image/png"}},
	}

	params, err := f.app.outboxChatSendParams(context.Background(), link, entry)
	if err != nil {
		t.Fatalf("outboxChatSendParams: %v", err)
	}
	refs, ok := params["images"].([]remote.ChatImageUpload)
	if !ok || len(refs) != 1 || refs[0].BlobID != id || len(refs[0].Data) != 0 {
		t.Fatalf("chat.send images = %#v, want one blob reference for %s", params["images"], id)
	}
	if err := link.Call(context.Background(), "chat.send", params, nil); err != nil {
		t.Fatalf("chat.send with blob ref: %v", err)
	}
	f.backend.mu.Lock()
	sentImages := append([][]remote.ChatImageUpload(nil), f.backend.sentImages...)
	f.backend.mu.Unlock()
	if len(sentImages) != 1 || len(sentImages[0]) != 1 || sentImages[0][0].BlobID != id || len(sentImages[0][0].Data) != 0 {
		t.Fatalf("host received images = %+v, want blob ref %s", sentImages, id)
	}
	stored, err := f.hostSvc.Blob(id)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("host blob = %d bytes, err %v; want %d bytes", len(stored), err, len(data))
	}

	// An older host without the capability still gets inline bytes.
	link.chatBlobImages.Store(false)
	legacy, err := f.app.outboxChatSendParams(context.Background(), link, entry)
	if err != nil {
		t.Fatalf("legacy outboxChatSendParams: %v", err)
	}
	inline, ok := legacy["images"].([]remote.ChatImageUpload)
	if !ok || len(inline) != 1 || inline[0].BlobID != "" || !bytes.Equal(inline[0].Data, data) {
		t.Fatalf("legacy chat.send images = %#v, want inline bytes", legacy["images"])
	}
}

func TestOutboxSendsAttachmentsAsBlobRefs(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()
	waitFor(t, "the host to advertise file attachments", 10*time.Second, func() bool {
		return link.SupportsChatAttachments()
	})
	data := []byte("%PDF-1.4 generic attachment")
	id := blobstore.ID(data)
	if _, err := f.clientSvc.PutBlob(data); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	entry := projectionOutboxEntry{
		ID: "outbox-pdf", ChatID: f.chatID, Text: "read this file",
		Attachments: []projectionAttachment{{
			BlobID: id, Name: "report.pdf", MediaType: "application/pdf", Size: int64(len(data)),
		}},
	}
	params, err := f.app.outboxChatSendParams(context.Background(), link, entry)
	if err != nil {
		t.Fatalf("outboxChatSendParams: %v", err)
	}
	if _, hasImages := params["images"]; hasImages {
		t.Fatalf("params unexpectedly included images: %+v", params)
	}
	refs, ok := params["attachments"].([]remote.ChatAttachmentUpload)
	if !ok || len(refs) != 1 || refs[0].BlobID != id || refs[0].Name != "report.pdf" || refs[0].Size != int64(len(data)) {
		t.Fatalf("chat.send attachments = %#v, want ref %s", params["attachments"], id)
	}
	if err := link.Call(context.Background(), "chat.send", params, nil); err != nil {
		t.Fatalf("chat.send with attachment ref: %v", err)
	}
	f.backend.mu.Lock()
	sent := append([][]remote.ChatAttachmentUpload(nil), f.backend.sentAttachments...)
	f.backend.mu.Unlock()
	if len(sent) != 1 || len(sent[0]) != 1 || sent[0][0].BlobID != id || sent[0][0].Name != "report.pdf" {
		t.Fatalf("host received attachments = %+v", sent)
	}
	stored, err := f.hostSvc.Blob(id)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("host blob = %d bytes, err %v; want %d bytes", len(stored), err, len(data))
	}

	link.chatAttachments.Store(false)
	if _, err := f.app.outboxChatSendParams(context.Background(), link, entry); !errors.Is(err, errOutboxAttachmentsUnsupported) {
		t.Fatalf("old host error = %v, want errOutboxAttachmentsUnsupported", err)
	}
}
