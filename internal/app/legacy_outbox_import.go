package app

import (
	"log"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

// importLegacyOutboxRows lands outbox rows queued by older builds
// (before sends became document writes) into the document library
// exactly once at startup, then deletes each entry:
//
//   - queued/sending rows become queued document deposits (the bound
//     host claims them after sync, or immediately when this machine
//     is the bound host) — unless the document already holds the
//     turn, which happens when a crash interrupted the old pump
//     between the host executing and the entry being marked sent.
//   - failed rows become plain history rows (visible, never executed).
//   - sent rows are dropped: their turns already executed.
//
// An entry whose append fails (local host unreachable) stays queued
// for the next startup. The import is idempotent via the entry's
// item id used as the document DocID.
func (a *App) importLegacyOutboxRows() {
	if a == nil || a.projection == nil || a.localDocs == nil {
		return
	}
	for _, entry := range a.projection.LegacyOutboxEntries() {
		if entry.State == outboxSent {
			a.projection.DeleteOutbox(entry.ID)
			continue
		}
		if a.legacyOutboxAlreadyInDoc(entry) {
			a.projection.DeleteOutbox(entry.ID)
			continue
		}
		meta, ok := a.projection.ChatMeta(entry.ChatID)
		if !ok {
			// The chat is gone from staging; its document tombstone
			// is the truth, so the queued message dies with it.
			a.projection.DeleteOutbox(entry.ID)
			continue
		}
		// A doc tombstone for this chat (already deleted on another
		// device) absorbs the row recreation below: the workspace
		// merge keeps Deleted regardless of field writes.
		if err := a.localDocs.CreateChatRow(meta); err != nil {
			log.Printf("legacy outbox import: create chat row %s: %v", entry.ChatID, err)
			continue
		}
		item := core.ChatItem{
			Kind:        core.ChatUser,
			Text:        entry.Text,
			Images:      a.legacyOutboxImages(entry),
			Attachments: legacyOutboxAttachments(entry),
			DocID:       entry.ItemID,
			Time:        time.UnixMilli(entry.CreatedMS),
		}
		if entry.State == outboxQueued || entry.State == outboxSending {
			item.ExecState = "queued"
		}
		if _, err := a.localDocs.AppendChatItem(entry.ChatID, item); err != nil {
			log.Printf("legacy outbox import: append to %s: %v", entry.ChatID, err)
			continue
		}
		a.projection.DeleteOutbox(entry.ID)
	}
}

// legacyOutboxAlreadyInDoc reports whether the document library
// already holds this entry's turn (same DocID, or a user row with the
// same text already carrying an exec record from the old pump's send).
func (a *App) legacyOutboxAlreadyInDoc(entry projectionOutboxEntry) bool {
	items, err := a.localDocs.LoadChatItems(entry.ChatID)
	if err != nil {
		return false
	}
	for _, item := range items {
		if item.Kind != core.ChatUser {
			continue
		}
		if item.DocID != "" && item.DocID == entry.ItemID {
			return true
		}
		if entry.Text != "" && item.Text == entry.Text && item.ExecState != "" {
			return true
		}
	}
	return false
}

func (a *App) legacyOutboxImages(entry projectionOutboxEntry) []core.ChatImage {
	if len(entry.Images) == 0 {
		return nil
	}
	images := make([]core.ChatImage, 0, len(entry.Images))
	for _, image := range entry.Images {
		out := core.ChatImage{Name: image.Name, MediaType: image.MediaType, BlobID: image.BlobID}
		if len(image.Data) > 0 {
			out.Data = image.Data
		} else if image.BlobID != "" && a.projection != nil {
			if data, _, _, err := a.projection.BlobRange(image.BlobID, 0, remote.MaxBlobBytes); err == nil && len(data) > 0 {
				out.Data = data
			}
		}
		images = append(images, out)
	}
	return images
}

func legacyOutboxAttachments(entry projectionOutboxEntry) []core.ChatAttachment {
	if len(entry.Attachments) == 0 {
		return nil
	}
	files := make([]core.ChatAttachment, 0, len(entry.Attachments))
	for _, attachment := range entry.Attachments {
		files = append(files, core.ChatAttachment{
			Name:      attachment.Name,
			MediaType: attachment.MediaType,
			Size:      attachment.Size,
			BlobID:    attachment.BlobID,
			Data:      attachment.Data,
		})
	}
	return files
}
