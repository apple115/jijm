package hostcore

import (
	"jijm/internal/core"
	"jijm/internal/model"
)

var _ core.ChatDocDeleteBackend = (*ChatRuntime)(nil)

// DeleteChatDoc writes the chat.delete tombstone for one chat into the
// workspace document through Docs.RemoveChat, so the operation enters the
// sync log and deletion propagates to every device. It is idempotent: a
// chat that does not exist or is already deleted is a successful no-op in
// the document store. It runs on the host loop through callUI, like
// UpdateChatPresentation, because it is a ChatRuntime mutation served to a
// remote client.
func (r *ChatRuntime) DeleteChatDoc(chatID string) error {
	if r == nil || r.cfg.Docs == nil || r.stopped {
		return model.ErrNotReady
	}
	return r.cfg.Docs.RemoveChat(chatID)
}
