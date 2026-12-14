package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"jijm/internal/remote"
)

// chatPresentationLink resolves the host connection that owns a chat's
// presentation fields (archive stamp and title). Direct-docStore unit tests
// have no projection or host runtime and return hosted=false so they persist
// straight to the injected store.
func (a *App) chatPresentationLink(c *chatState) (*remoteChatLink, bool, error) {
	if c == nil || strings.TrimSpace(c.meta.ID) == "" {
		return nil, false, nil
	}
	if a.projection == nil && a.remoteHosts == nil && a.localHostEndpoint == nil {
		return nil, false, nil
	}
	link, err := a.botHostLink(a.chatHostID(c))
	return link, true, err
}

// submitChatPresentation sends an archive or title change to the chat's host.
// An older host without chat.presentation answers "unsupported" and keeps the
// desktop's local projection; a brand-new local draft unknown to the host also
// keeps its local state. Any other failure invokes onFail on the UI loop so
// the caller can revert the optimistic local copy.
func (a *App) submitChatPresentation(c *chatState, title *string, archived *bool, onFail func(error)) {
	link, hosted, err := a.chatPresentationLink(c)
	if !hosted {
		return
	}
	if err != nil {
		if onFail != nil {
			onFail(err)
		}
		return
	}
	chatID := strings.TrimSpace(c.meta.ID)
	params := map[string]any{"chat_id": chatID}
	if title != nil {
		params["title"] = *title
	}
	if archived != nil {
		params["archived"] = *archived
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := link.Call(ctx, "chat.presentation", params, nil)
		a.submit(func() {
			if a.stopping || err == nil {
				return
			}
			var protoErr *remote.ProtocolError
			if errors.As(err, &protoErr) {
				if protoErr.Code == "unsupported" {
					return
				}
				if protoErr.Code == "unknown_chat" {
					if cur := a.chatByID(chatID); cur != nil && len(cur.items) == 0 {
						return
					}
				}
			}
			if onFail != nil {
				onFail(err)
			}
			a.publishUI()
		})
	}()
}
