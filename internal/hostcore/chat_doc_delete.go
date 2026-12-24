package hostcore

import (
	"jijm/internal/core"
	"jijm/internal/model"
)

var _ core.ChatDocDeleteBackend = (*ChatRuntime)(nil)

func (r *ChatRuntime) DeleteChatDoc(chatID string) error {
	if r == nil || r.cfg.Docs == nil || r.stopped.Load() {
		return model.ErrNotReady
	}
	return r.cfg.Docs.RemoveChat(chatID)
}
