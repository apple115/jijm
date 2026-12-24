package hostcore

import (
	"strings"

	"jijm/internal/core"
	"jijm/internal/model"
)

const (
	mirrorDefaultLimit = 50
	mirrorMaxLimit     = 200
)

var _ core.ChatMirrorBackend = (*ChatRuntime)(nil)

// FullChatItems serves one page of a chat's full synced history for
// chat.mirror, the read that lets a client away from the live projection
// pull every item the document store holds, past the last-200 window
// chat.open projects.
//
// It is read-only and deliberately touches nothing the host loop owns: no
// r.chats entry, no runtimeSession items, revision or observed-checkout
// scan — only the DocService surface (ChatMeta, LoadChatItems and the
// ProjectList read inside fileOrigin). The localstore service takes its own
// lock for those reads and they may block on disk IO, which is exactly why
// the remote server calls this from a connection goroutine instead of
// callUI; racing a concurrent host-loop read of the same document is safe
// because the service serializes the reads itself. Nothing here writes, so
// no projection version or cursor moves.
//
// Pagination follows the chat.mirror wire contract: limit at or below zero
// means 50, a limit over 200 is truncated to 200, a negative offset means
// 0, and an offset at or past total answers an empty (non-nil) page with
// the correct total. Items are projected exactly like CaptureChat's page —
// projectChatItem per row, then assistant picture references resolved on
// the same page — with fileOrigin(meta) as the fallback origin.
func (r *ChatRuntime) FullChatItems(chatID string, offset, limit int) ([]model.ChatItem, int, error) {
	if r == nil || r.cfg.Docs == nil {
		return nil, 0, model.ErrNotReady
	}
	// localstore.ChatMeta already folds a deleted chat into !ok (its
	// workspace row is a tombstone and core.Chat carries no Deleted flag
	// to check here), so unknown and deleted chats answer alike.
	meta, ok := r.cfg.Docs.ChatMeta(chatID)
	if !ok {
		return nil, 0, model.ErrRemoteUnknownChat
	}
	items, err := r.cfg.Docs.LoadChatItems(chatID)
	if err != nil {
		return nil, 0, model.ErrNotReady
	}
	total := len(items)
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = mirrorDefaultLimit
	}
	if limit > mirrorMaxLimit {
		limit = mirrorMaxLimit
	}
	if offset >= total {
		return []model.ChatItem{}, total, nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := items[offset:end]

	// The fallback origin is CaptureChat's per-item origin lookup with the
	// chat's own meta: items stored without one (the common case for synced
	// history) resolve their picture references against this chat's
	// project root instead of missing them.
	fallbackOrigin := r.fileOrigin(meta)
	out := make([]model.ChatItem, 0, len(page))
	var images []assistantImageSource
	for i, item := range page {
		out = append(out, projectChatItem(item))
		if item.Kind != core.ChatAssistant || (!strings.Contains(item.Text, "![") && !strings.Contains(item.Text, "/")) {
			continue
		}
		origin := item.FileOrigin
		if origin.ChatID == "" && origin.Err == "" {
			origin = fallbackOrigin
		}
		if origin.Err == "" && origin.Target.On == "" {
			images = append(images, assistantImageSource{index: i, root: origin.Target.Root, text: item.Text})
		}
	}
	for _, source := range images {
		out[source.index].Images = assistantImageRefs(source.text, source.root)
	}
	return out, total, nil
}
