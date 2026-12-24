package app

import (
	"strings"

	"jijm/internal/core"
)

// persistChatText records a changed row text in the chat document. It is a
// no-op for a row that never reached a document (a run card, a transcript
// row, or one written while the local service was unavailable).
func (a *App) persistChatText(c *chatState, item ChatItem, text string) {
	if a.localDocs == nil || c == nil || item.DocID == "" {
		return
	}
	if err := a.localDocs.SetChatItemText(c.meta.ID, item.DocID, text); err != nil {
		a.notify("保存聊天记录失败："+err.Error(), true)
	}
}

// persistChatFields records changed LWW fields of one row in one batch, so a
// tool completion costs one document write rather than one per field.
func (a *App) persistChatFields(c *chatState, item ChatItem, fields map[string]any) {
	if a.localDocs == nil || c == nil || item.DocID == "" || len(fields) == 0 {
		return
	}
	if err := a.localDocs.SetChatItemFields(c.meta.ID, item.DocID, fields); err != nil {
		a.notify("保存聊天记录失败："+err.Error(), true)
	}
}

func deriveChatDocRows(items []ChatItem) {
	for i := range items {
		it := &items[i]
		if it.Kind == ChatTool {
			if it.ToolDetail == "" && len(it.ToolInput) > 0 {
				it.ToolDetail = toolCommand(it.ToolName, it.ToolInput)
			}
			if len(it.Files) == 0 && len(it.ToolInput) > 0 {
				it.Files = chatToolFiles(it.ToolName, it.ToolInput)
			}
			continue
		}
		if len(it.Files) == 0 && it.Kind == ChatAssistant {
			it.Files = chatTextFiles(it.Text)
		}
	}
}

// chatDocRefresh is one in-flight re-read of an open chat's document. The
// generation and identity guards make a result harmless when the chat was
// switched, restarted, or rebound while the read ran.
type chatDocRefresh struct {
	chatID     string
	sessionID  string
	projectID  string
	generation int
}

// refreshChatDocProjection re-reads an open chat's document after a document
// change, so rows a peer's ops added or updated (a host's assistant reply and
// item.exec state above all) become visible without a restart. It reads off
// the UI thread, like the selection replay, and keeps the current selection
// and list anchor: rows are merged by document id, never replaced wholesale.
func (a *App) refreshChatDocProjection(chatID string) {
	if a.localDocs == nil {
		return
	}
	c := a.chatByID(chatID)
	if c == nil {
		// The chat is not in the projection; its next selection reads the
		// document anyway.
		return
	}
	if chatOwnedByTranscript(c) {
		// A transcript replay installed this conversation; document rows
		// would duplicate it and the replay already owns the chat.
		return
	}
	service := a.localDocs
	req := chatDocRefresh{
		chatID:     chatID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		generation: c.generation,
	}
	go func() {
		items, err := service.LoadChatItems(req.chatID)
		deriveChatDocRows(items)
		a.submit(func() { a.applyChatDocRefresh(req, items, err) })
	}()
}

// chatOwnedByTranscript reports a projection built from a Claude transcript
// with no document rows yet. Opening the document layer later must not append
// the same history a second time.
func chatOwnedByTranscript(c *chatState) bool {
	transcript, document := false, false
	for _, it := range c.items {
		switch {
		case strings.HasPrefix(it.ID, historyRowPrefix):
			transcript = true
		case strings.HasPrefix(it.ID, docRowPrefix):
			document = true
		}
	}
	return transcript && !document
}

// applyChatDocRefresh installs one document re-read into an open projection.
// A read failure leaves the visible rows alone: the next document change
// tries again.
func (a *App) applyChatDocRefresh(req chatDocRefresh, items []ChatItem, err error) {
	if err != nil {
		return
	}
	c := a.chatByID(req.chatID)
	if c == nil {
		return
	}
	if c.generation != req.generation || c.meta.SessionID != req.sessionID ||
		c.meta.ProjectID != req.projectID {
		// The projection belongs to a state the chat has left.
		return
	}
	live := c.items
	if len(items) > 0 {
		// Real document rows supersede a replay-failure notice.
		live = withoutHistoryNotice(live)
	}
	c.items = mergeDocRefreshRows(items, live)
	// touchItems invalidates the row memo; the list is keyed by row id, so
	// untouched rows keep the person's scroll anchor and an unchanged
	// selection is not re-made.
	c.touchItems()
	a.mirrorActive(c)
	a.pruneChatRowState()
	if req.chatID == a.activeChatID {
		if a.agentChangesOpen() {
			a.loadAgentChangeFiles()
		}
		a.syncHostPanelsForActive()
		a.publishUI()
	}
}

// mergeDocRefreshRows merges fresh document rows into an existing projection.
// Document rows are authoritative and keep document order. A live row (an
// active sidecar's row that the document copy may lag behind) keeps its place
// for the same document id instead of being replaced; live rows with no document
// id are newer than the read and stay at the end. Document rows the read no
// longer returns are dropped.
func mergeDocRefreshRows(docRows, live []ChatItem) []ChatItem {
	liveByDocID := make(map[string]int, len(live))
	for i, it := range live {
		if it.DocID == "" || strings.HasPrefix(it.ID, docRowPrefix) {
			continue
		}
		liveByDocID[it.DocID] = i
	}
	used := make([]bool, len(live))
	out := make([]ChatItem, 0, len(docRows)+len(live))
	for _, docRow := range docRows {
		if i, ok := liveByDocID[docRow.DocID]; ok && !used[i] {
			used[i] = true
			out = append(out, mergeLiveRow(docRow, live[i]))
			continue
		}
		out = append(out, docRow)
	}
	for i, it := range live {
		if used[i] || strings.HasPrefix(it.ID, docRowPrefix) {
			continue
		}
		out = core.InsertTurnOrderedItem(out, it)
	}
	return out
}

// replayChatDocHistory rebuilds a chat from its document. It goes through
// the same merge and notice path as a transcript replay, with the chat's
// current session and project as the request guard.
func (a *App) replayChatDocHistory(c *chatState) {
	if c == nil || a.localDocs == nil {
		return
	}
	service := a.localDocs
	req := &historyItem{
		chatID:     c.meta.ID,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		generation: c.generation,
		seq:        c.seq,
		retry:      hasHistoryNotice(c),
	}
	hostBound := a.chatIsRemote(c)
	go func() {
		items, err := service.LoadChatItems(req.chatID)
		deriveChatDocRows(items)
		if err == nil && len(items) == 0 && req.sessionID != "" && hostBound {
			// The workspace row (session already stamped by the bound
			// host) reached this machine ahead of the chat document.
			// The history exists; no local copy has landed yet, so the
			// thread says so instead of showing a silent blank that
			// reads as an empty chat (spec §3/§7.3).
			err = errChatNotSyncedLocally
		}
		a.submit(func() { a.applyChatHistory(req, items, err) })
	}()
}
