package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"jijm/internal/remote"
)

// Offline mirror fallback (desktop only). Opening a chat whose bound host
// is offline and whose local projection holds no rows asks the local host
// for the chat's full synced history over chat.mirror. The rows are shown
// and cached locally, but the mirror version is never recorded: it is not
// the bound host's projection version, and writing it as one would poison
// the resume cursor the next chat.open sends that host.
//
// The fetch runs on a background goroutine over plain data only; every
// chat mutation happens back on the UI thread through a.submit, guarded
// by the same generation/session/project identity replayChatDocHistory
// uses.

const (
	// chatMirrorPageSize is the contract page size for chat.mirror.
	chatMirrorPageSize = 50
	// chatMirrorPageTimeout bounds one chat.mirror page.
	chatMirrorPageTimeout = 10 * time.Second
	// chatMirrorMissingText is the one notice row a missing mirror leaves.
	chatMirrorMissingText = "尚未同步到本机"
	// chatMirrorMissingIDPrefix keeps the missing notice's id stable per
	// chat, so it is added once and never duplicated on a reopen.
	chatMirrorMissingIDPrefix = "mirror-missing:"
)

// chatMirrorPage is one chat.mirror response page.
type chatMirrorPage struct {
	Items  []remote.ChatItem `json:"items"`
	Total  int               `json:"total"`
	Offset int               `json:"offset"`
}

// chatMirrorRequest is one mirror fetch resolved on the UI thread before
// the background read. The fields are plain data; the goroutine never
// touches App or chatState.
type chatMirrorRequest struct {
	chatID     string
	sessionID  string
	projectID  string
	generation int
}

// chatMirrorCaller is the slice of a chat link the mirror fetch needs.
type chatMirrorCaller interface {
	Call(ctx context.Context, method string, params, result any) error
}

// maybeFetchMirrorHistory starts a mirror fetch when every fallback
// precondition holds. It runs on the UI thread (from replayChatHistory at
// selection time); any condition failing returns without side effects.
func (a *App) maybeFetchMirrorHistory(c *chatState) {
	if a == nil || a.mobileMode || c == nil || a.projection == nil {
		return
	}
	if c.mirrorFetching || c.mirrorMissing {
		return
	}
	hostID := a.chatHostID(c)
	if hostID == "" || hostID == a.localExecutionHostID() {
		return
	}
	if bound := a.remoteChatLinkForHost(hostID); bound != nil && bound.State() == remoteChatOnline {
		// The bound host serves the live projection; a mirror would only
		// race it. Never send chat.mirror in this state.
		return
	}
	if a.chatHasProjectionRows(c.meta.ID) {
		return
	}
	local := a.remoteChatLinkForHost(a.localExecutionHostID())
	if local == nil || local.State() != remoteChatOnline {
		return
	}
	c.mirrorFetching = true
	req := chatMirrorRequest{
		chatID:     c.meta.ID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		generation: c.generation,
	}
	go func() {
		items, total, missing, err := fetchChatMirrorHistory(local, req.chatID)
		a.submit(func() { a.applyChatMirrorHistory(req, local, items, total, missing, err) })
	}()
}

// fetchChatMirrorHistory pages the full chat.mirror history from caller.
// Any page error discards every page fetched so far: a half history must
// never be installed or cached. An unknown_chat protocol error is
// reported separately as missing, so the caller can say the chat has not
// synced to this machine yet instead of staying silent.
func fetchChatMirrorHistory(caller chatMirrorCaller, chatID string) (items []remote.ChatItem, total int, missing bool, err error) {
	if caller == nil {
		return nil, 0, false, errors.New("chat.mirror: no caller")
	}
	if strings.TrimSpace(chatID) == "" {
		return nil, 0, true, fmt.Errorf("chat.mirror: empty chat_id")
	}
	var all []remote.ChatItem
	offset := 0
	for {
		ctx, cancel := context.WithTimeout(context.Background(), chatMirrorPageTimeout)
		var page chatMirrorPage
		callErr := caller.Call(ctx, "chat.mirror", map[string]any{
			"chat_id": chatID,
			"offset":  offset,
			"limit":   chatMirrorPageSize,
		}, &page)
		cancel()
		if callErr != nil {
			if isRemoteUnknownChatError(callErr) {
				return nil, 0, true, callErr
			}
			return nil, 0, false, callErr
		}
		total = page.Total
		if len(page.Items) == 0 {
			break
		}
		all = append(all, page.Items...)
		offset += len(page.Items)
		if total > 0 && len(all) >= total {
			break
		}
	}
	return all, total, false, nil
}

// applyChatMirrorHistory installs one finished mirror fetch on the UI
// thread. A result whose chat was restarted, rebound to another session
// or project, or removed meanwhile is dropped after clearing the
// in-flight mark.
func (a *App) applyChatMirrorHistory(req chatMirrorRequest, local *remoteChatLink, items []remote.ChatItem, total int, missing bool, err error) {
	c := a.chatByID(req.chatID)
	if c != nil {
		c.mirrorFetching = false
	}
	if c == nil {
		return
	}
	if c.generation != req.generation || c.meta.SessionID != req.sessionID ||
		c.meta.ProjectID != req.projectID {
		return
	}
	if err != nil && !missing {
		// A failed page discarded the whole fetch in
		// fetchChatMirrorHistory; a later selection may retry.
		return
	}
	if missing || len(items) == 0 {
		// unknown_chat or total=0: the local host holds no copy of this
		// chat yet. The notice is memory only (never queued to the
		// projection), so a restart retries the fetch.
		c.mirrorMissing = true
		a.appendChatMirrorMissingNotice(c)
		return
	}
	if local == nil {
		return
	}
	origin := a.chatFileOriginFor(c)
	rows := make([]ChatItem, 0, len(items))
	for _, item := range items {
		row := local.remoteRow(item)
		row.FileOrigin = origin
		rows = append(rows, row)
	}
	c.items = mergeHistoryRows(rows, c.items)
	c.touchItems()
	if a.activeChatID == c.meta.ID {
		a.mirrorActive(c)
		a.publishUI()
	}
	// Persist the mirror rows only. QueueChatVersion is deliberately not
	// called: a mirror page carries no bound-host projection version, and
	// recording one would let a later chat.open resume from a cursor this
	// app never received from that host, silently dropping history.
	if a.projection != nil {
		a.projection.QueueChatItems(req.chatID, rows)
	}
}

// appendChatMirrorMissingNotice adds the one-time not-synced notice row.
// Its id is stable per chat and checked first, so reopening the chat in
// this process never stacks a second copy. The row is never persisted.
func (a *App) appendChatMirrorMissingNotice(c *chatState) {
	if c == nil {
		return
	}
	id := chatMirrorMissingIDPrefix + c.meta.ID
	for _, item := range c.items {
		if item.ID == id {
			return
		}
	}
	c.items = append(c.items, ChatItem{
		ID:   id,
		Kind: ChatNotice,
		Text: chatMirrorMissingText,
		Time: time.Now(),
	})
	c.touchItems()
	if a.activeChatID == c.meta.ID {
		a.mirrorActive(c)
		a.publishUI()
	}
}
