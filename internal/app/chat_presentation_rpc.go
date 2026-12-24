package app

import (
	"context"
	"strings"
	"time"
)

// chatPresentationLink resolves the host connection that owns a chat's
// presentation fields (archive stamp and title). Direct-docStore unit tests
// have no projection or host runtime and return hosted=false so they persist
// straight to the injected store. The phone in localstore mode is the same
// shape: its title/archive writes already landed in its own document
// library and reach the bound host through the sync log, so the RPC (and
// its projection-backed pending queue) must not roll an offline change
// back.
func (a *App) chatPresentationLink(c *chatState) (*remoteChatLink, bool, error) {
	if c == nil || strings.TrimSpace(c.meta.ID) == "" {
		return nil, false, nil
	}
	if a.mobileMode && a.localStore() != nil {
		return nil, false, nil
	}
	if a.projection == nil && a.remoteHosts == nil && a.localHostEndpoint == nil {
		return nil, false, nil
	}
	link, err := a.botHostLink(a.chatHostID(c))
	return link, true, err
}

// submitChatPresentation sends an archive or title change to the chat's host.
//
// The local change has already been applied and persisted by the caller, so
// a host that cannot be reached must not roll it back: while the owning
// link is offline (or has no link at all) the change joins the durable
// pending_presentations queue and replays when the link next comes online.
// When the link is online the call runs on a goroutine and its failure is
// classified by classifyPresentationFailure: an explicit refusal
// (bad_request/chat_refused) is the only failure that still invokes onFail
// so the caller can revert its optimistic copy and tell the person; an
// older host without chat.presentation ("unsupported"), or a brand-new
// local draft unknown to the host, keeps the local state silently; every
// other failure queues the change and keeps the local state.
func (a *App) submitChatPresentation(c *chatState, title *string, archived *bool, onFail func(error)) {
	link, hosted, err := a.chatPresentationLink(c)
	if !hosted {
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
	pending := pendingPresentation{
		ChatID:   chatID,
		Title:    cloneStringPtr(title),
		Archived: cloneBoolPtr(archived),
	}
	if err != nil {
		if a.queuePendingPresentation(pending) {
			return
		}
		if onFail != nil {
			onFail(err)
		}
		return
	}
	if link == nil || link.State() != remoteChatOnline {
		if a.queuePendingPresentation(pending) {
			return
		}
		if onFail != nil {
			onFail(errRemoteChatOffline)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := link.Call(ctx, "chat.presentation", params, nil)
		a.submit(func() {
			if a.stopping || err == nil {
				return
			}
			cur := a.chatByID(chatID)
			unknownChatExempt := cur != nil && len(cur.items) == 0
			switch classifyPresentationFailure(err, unknownChatExempt) {
			case presentationFailureDrop:
				return
			case presentationFailureRollback:
				if onFail != nil {
					onFail(err)
				}
			default: // presentationFailurePending
				if a.queuePendingPresentation(pending) {
					a.publishUI()
					return
				}
				if onFail != nil {
					onFail(err)
				}
			}
			a.publishUI()
		})
	}()
}
