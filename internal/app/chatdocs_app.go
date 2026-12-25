package app

import (
	"strings"

	"jijm/internal/core"
)

func (a *App) persistChatText(c *chatState, item ChatItem, text string) {
	if a.localDocs == nil || c == nil || item.DocID == "" {
		return
	}
	if err := a.localDocs.SetChatItemText(c.meta.ID, item.DocID, text); err != nil {
		a.notify("保存聊天记录失败："+err.Error(), true)
	}
}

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

type chatDocRefresh struct {
	chatID     string
	sessionID  string
	projectID  string
	generation int
}

func (a *App) refreshChatDocProjection(chatID string) {
	if a.localDocs == nil {
		return
	}
	c := a.chatByID(chatID)
	if c == nil {

		return
	}
	if chatOwnedByTranscript(c) {

		return
	}
	if a.docRefreshBusy[chatID] {
		if a.docRefreshAgain == nil {
			a.docRefreshAgain = make(map[string]bool)
		}
		a.docRefreshAgain[chatID] = true
		return
	}
	if a.docRefreshBusy == nil {
		a.docRefreshBusy = make(map[string]bool)
	}
	a.docRefreshBusy[chatID] = true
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
		a.submit(func() {
			a.applyChatDocRefresh(req, items, err)
			delete(a.docRefreshBusy, req.chatID)
			if a.docRefreshAgain[req.chatID] {
				delete(a.docRefreshAgain, req.chatID)
				a.refreshChatDocProjection(req.chatID)
			}
		})
	}()
}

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

		return
	}
	live := c.items
	if len(items) > 0 {

		live = withoutHistoryNotice(live)
	}
	c.items = mergeDocRefreshRows(items, live)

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

			err = errChatNotSyncedLocally
		}
		a.submit(func() { a.applyChatHistory(req, items, err) })
	}()
}
