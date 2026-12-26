package app

import (
	"fmt"
	"strings"

	"jijm/internal/core"
)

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
	if c.meta.ID != a.activeChatID && len(c.items) == 0 {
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
		page, err := service.LoadChatItemsPage(req.chatID, -1, core.DefaultChatPageSize)
		deriveChatDocRows(page.Items)
		a.submit(func() {
			a.applyChatDocPageRefresh(req, page, err)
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
	a.applyChatDocPageRefresh(req, core.ChatItemsPage{
		Items:      items,
		StartIndex: 0,
		Total:      len(items),
	}, err)
}

func (a *App) applyChatDocPageRefresh(req chatDocRefresh, page core.ChatItemsPage, err error) {
	if err != nil {
		logChatDiagWarn("chat.doc_page_refresh.err", map[string]any{
			"chat_id": req.chatID,
			"err":     err,
		})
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
	prevLen := len(c.items)
	prevFirst, prevLast := chatItemBounds(c.items)
	prevLoadedStart := c.docLoadedStart
	prevHasMore := c.docHasMoreBefore
	live := c.items
	if len(page.Items) > 0 {
		live = withoutHistoryNotice(live)
	}
	var keptOlder int
	c.items, keptOlder = mergeDocPageRefreshRows(page.Items, live)
	c.docTotal = page.Total
	if keptOlder > 0 && c.docLoadedStart < page.StartIndex {
		if c.docLoadedStart < 0 {
			c.docLoadedStart = 0
		}
	} else {
		c.docLoadedStart = page.StartIndex
	}
	c.docHasMoreBefore = c.docLoadedStart > 0
	if len(c.items) != prevLen || c.docHasMoreBefore != prevHasMore || c.docLoadedStart != prevLoadedStart || chatDiagDocMismatch(c) {
		first, last := chatItemBounds(c.items)
		pageFirst, pageLast := chatItemBounds(page.Items)
		fn := logChatDiag
		if len(c.items) < prevLen || chatDiagDocMismatch(c) {
			fn = logChatDiagWarn
		}
		fn("chat.doc_page_refresh", map[string]any{
			"chat_id":      req.chatID,
			"prev_len":     prevLen,
			"next_len":     len(c.items),
			"page_len":     len(page.Items),
			"page_start":   page.StartIndex,
			"page_total":   page.Total,
			"kept_older":   keptOlder,
			"prev_start":   prevLoadedStart,
			"loaded_start": c.docLoadedStart,
			"has_more":     c.docHasMoreBefore,
			"prev_first":   prevFirst,
			"prev_last":    prevLast,
			"page_first":   pageFirst,
			"page_last":    pageLast,
			"next_first":   first,
			"next_last":    last,
		})
	}

	c.touchItems()
	a.mirrorActive(c)
	a.pruneChatRowState()
	if req.chatID != a.activeChatID {
		a.evictInactiveChatItems()
	}
	if req.chatID == a.activeChatID {
		a.refreshChatAuxiliaryDocs(req.chatID)
		if a.agentChangesOpen() {
			a.loadAgentChangeFiles()
		}
		a.syncHostPanelsForActive()
		a.publishUI()
	}
}

func isPersistedChatRow(it ChatItem) bool {
	return strings.HasPrefix(it.ID, docRowPrefix) || strings.HasPrefix(it.ID, remoteRowPrefix)
}

func mergeDocPageRefreshRows(docRows, live []ChatItem) ([]ChatItem, int) {
	if len(docRows) == 0 {
		return mergeDocRefreshRows(docRows, live), 0
	}
	pageDocIDs := make(map[string]bool, len(docRows))
	for _, row := range docRows {
		if row.DocID != "" {
			pageDocIDs[row.DocID] = true
		}
	}
	// Preserve already-loaded older persisted rows that precede the refreshed tail page.
	firstInPage := -1
	for i, it := range live {
		if it.DocID != "" && pageDocIDs[it.DocID] {
			firstInPage = i
			break
		}
	}
	var olderPrefix []ChatItem
	tailLive := live
	if firstInPage > 0 {
		for _, it := range live[:firstInPage] {
			if isPersistedChatRow(it) {
				olderPrefix = append(olderPrefix, it)
			}
		}
		tailLive = live[firstInPage:]
	}
	mergedTail, rescuedOlder := mergeDocRefreshSplit(docRows, tailLive)
	if len(olderPrefix) == 0 && len(rescuedOlder) == 0 {
		return mergedTail, 0
	}
	out := make([]ChatItem, 0, len(olderPrefix)+len(rescuedOlder)+len(mergedTail))
	out = append(out, olderPrefix...)
	out = append(out, rescuedOlder...)
	out = append(out, mergedTail...)
	return out, len(olderPrefix) + len(rescuedOlder)
}

func mergeDocRefreshRows(docRows, live []ChatItem) []ChatItem {
	merged, rescuedOlder := mergeDocRefreshSplit(docRows, live)
	if len(rescuedOlder) == 0 {
		return merged
	}
	out := make([]ChatItem, 0, len(rescuedOlder)+len(merged))
	out = append(out, rescuedOlder...)
	out = append(out, merged...)
	return out
}

func mergeDocRefreshSplit(docRows, live []ChatItem) (merged []ChatItem, older []ChatItem) {
	liveByDocID := make(map[string]int, len(live))
	for i, it := range live {
		if it.DocID == "" || strings.HasPrefix(it.ID, docRowPrefix) {
			continue
		}
		liveByDocID[it.DocID] = i
	}
	used := make([]bool, len(live))
	merged = make([]ChatItem, 0, len(docRows)+len(live))
	for _, docRow := range docRows {
		if i, ok := liveByDocID[docRow.DocID]; ok && !used[i] {
			used[i] = true
			merged = append(merged, mergeLiveRow(docRow, live[i]))
			continue
		}
		merged = append(merged, docRow)
	}
	headTime := len(docRows) > 0 && !docRows[0].Time.IsZero()
	var olderUserIDs map[string]bool
	for i, it := range live {
		if used[i] || strings.HasPrefix(it.ID, docRowPrefix) {
			continue
		}
		// Never append an older persisted remote row behind a newer doc tail page.
		olderByTime := headTime && isPersistedChatRow(it) && !it.Time.IsZero() && it.Time.Before(docRows[0].Time)
		olderByTurn := it.ReplyTo != "" && olderUserIDs[it.ReplyTo]
		if olderByTime || olderByTurn {
			if it.Kind == ChatUser && it.DocID != "" {
				if olderUserIDs == nil {
					olderUserIDs = make(map[string]bool)
				}
				olderUserIDs[it.DocID] = true
			}
			older = core.InsertTurnOrderedItem(older, it)
			continue
		}
		merged = core.InsertTurnOrderedItem(merged, it)
	}
	return merged, older
}

func prependOlderDocRows(older, existing []ChatItem) []ChatItem {
	if len(older) == 0 {
		return existing
	}
	existingIdx := make(map[string]int, len(existing))
	for i, it := range existing {
		key := liveRowKey(it)
		if key != "" {
			if _, exists := existingIdx[key]; !exists {
				existingIdx[key] = i
			}
		}
	}
	seenOlder := make(map[string]bool, len(older))
	var prefix []ChatItem
	var upgraded []ChatItem
	for _, it := range older {
		key := liveRowKey(it)
		if key != "" && seenOlder[key] {
			continue
		}
		if key != "" {
			seenOlder[key] = true
		}
		if idx, ok := existingIdx[key]; key != "" && ok {
			cur := existing[idx]
			if upgraded != nil {
				cur = upgraded[idx]
			}
			// Upgrade an already-rendered remote projection row to its canonical doc row.
			if strings.HasPrefix(it.ID, docRowPrefix) && strings.HasPrefix(cur.ID, remoteRowPrefix) {
				if upgraded == nil {
					upgraded = make([]ChatItem, len(existing))
					copy(upgraded, existing)
				}
				upgraded[idx] = mergeLiveRow(it, cur)
			}
			continue
		}
		prefix = append(prefix, it)
	}
	tail := existing
	if upgraded != nil {
		tail = upgraded
	}
	if len(prefix) == 0 {
		return tail
	}
	out := make([]ChatItem, 0, len(prefix)+len(tail))
	out = append(out, prefix...)
	out = append(out, tail...)
	return out
}

func hasDocRows(c *chatState) bool {
	if c == nil {
		return false
	}
	for _, it := range c.items {
		if strings.HasPrefix(it.ID, docRowPrefix) {
			return true
		}
	}
	return false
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
		page, err := service.LoadChatItemsPage(req.chatID, -1, core.DefaultChatPageSize)
		deriveChatDocRows(page.Items)
		if err == nil && len(page.Items) == 0 && req.sessionID != "" && hostBound {
			err = errChatNotSyncedLocally
		}
		a.submit(func() { a.applyChatHistoryPage(req, page, err) })
	}()
}

func (a *App) applyChatHistoryPage(req *historyItem, page core.ChatItemsPage, err error) {
	if req == nil || req.applied {
		return
	}
	c := a.chatByID(req.chatID)
	prevLen := 0
	if c != nil {
		prevLen = len(c.items)
	}
	if err == nil && c != nil && c.generation == req.generation &&
		c.meta.SessionID == req.sessionID && c.meta.ProjectID == req.projectID {
		c.docTotal = page.Total
		c.docLoadedStart = page.StartIndex
		c.docHasMoreBefore = page.HasMoreBefore
		if hasHistoryRows(c) && !hasDocRows(c) {
			// Live remote rows arrived before doc history replay finished:
			// still merge the canonical doc tail page so timestamps and pagination stay accurate.
			req.applied = true
			c.historyPending = false
			origin := a.chatFileOriginFor(c)
			for i := range page.Items {
				page.Items[i].FileOrigin = origin
			}
			c.items, _ = mergeDocPageRefreshRows(page.Items, withoutHistoryNotice(c.items))
			first, last := chatItemBounds(c.items)
			fn := logChatDiag
			if len(c.items) < prevLen || chatDiagDocMismatch(c) {
				fn = logChatDiagWarn
			}
			fn("chat.history_page", map[string]any{
				"chat_id":       req.chatID,
				"branch":        "merge_over_live",
				"prev_len":      prevLen,
				"next_len":      len(c.items),
				"page_len":      len(page.Items),
				"page_start":    page.StartIndex,
				"page_total":    page.Total,
				"page_has_more": page.HasMoreBefore,
				"next_first":    first,
				"next_last":     last,
			})
			c.touchItems()
			a.mirrorActive(c)
			a.syncChats()
			a.pruneChatRowState()
			if req.chatID == a.activeChatID {
				a.refreshChatAuxiliaryDocs(req.chatID)
				a.publishUI()
			}
			return
		}
	}
	a.applyChatHistory(req, page.Items, err)
	if c != nil {
		first, last := chatItemBounds(c.items)
		fn := logChatDiag
		if err != nil || len(c.items) < prevLen || chatDiagDocMismatch(c) {
			fn = logChatDiagWarn
		}
		fn("chat.history_page", map[string]any{
			"chat_id":       req.chatID,
			"branch":        "apply_history",
			"prev_len":      prevLen,
			"next_len":      len(c.items),
			"page_len":      len(page.Items),
			"page_start":    page.StartIndex,
			"page_total":    page.Total,
			"page_has_more": page.HasMoreBefore,
			"loaded_start":  c.docLoadedStart,
			"has_more":      c.docHasMoreBefore,
			"next_first":    first,
			"next_last":     last,
			"err":           err,
		})
	}
	if err == nil && req.chatID == a.activeChatID {
		a.refreshChatAuxiliaryDocs(req.chatID)
	}
}

func (a *App) loadOlderChatPage(chatID string) {
	if a.localDocs == nil {
		return
	}
	c := a.chatByID(chatID)
	if c == nil || !c.docHasMoreBefore || c.docLoadingOlder || c.docLoadedStart <= 0 {
		return
	}
	c.docLoadingOlder = true
	before := c.docLoadedStart
	gen := c.generation
	pageSeq := c.docPageSeq
	service := a.localDocs
	if chatID == a.activeChatID {
		a.publishUI()
	}
	go func() {
		page, err := service.LoadChatItemsPage(chatID, before, core.DefaultChatPageSize)
		deriveChatDocRows(page.Items)
		a.submit(func() {
			cur := a.chatByID(chatID)
			if cur == nil || cur.generation != gen || cur.docPageSeq != pageSeq {
				logChatDiag("chat.load_older.stale", map[string]any{
					"chat_id":  chatID,
					"before":   before,
					"page_len": len(page.Items),
					"err":      err,
				})
				return
			}
			cur.docLoadingOlder = false
			if err != nil {
				logChatDiagWarn("chat.load_older.err", map[string]any{
					"chat_id": chatID,
					"before":  before,
					"err":     err,
				})
				if chatID == a.activeChatID {
					a.publishUI()
				}
				return
			}
			prevLen := len(cur.items)
			prevStart := cur.docLoadedStart
			origin := a.chatFileOriginFor(cur)
			for i := range page.Items {
				page.Items[i].FileOrigin = origin
			}
			cur.items = prependOlderDocRows(page.Items, cur.items)
			if page.Total > cur.docTotal {
				cur.docTotal = page.Total
			}
			if page.StartIndex < cur.docLoadedStart {
				cur.docLoadedStart = page.StartIndex
			}
			cur.docHasMoreBefore = page.HasMoreBefore && cur.docLoadedStart > 0 && len(page.Items) > 0
			first, last := chatItemBounds(cur.items)
			fn := logChatDiag
			if len(cur.items) < prevLen || chatDiagDocMismatch(cur) {
				fn = logChatDiagWarn
			}
			fn("chat.load_older", map[string]any{
				"chat_id":       chatID,
				"before":        before,
				"prev_len":      prevLen,
				"next_len":      len(cur.items),
				"page_len":      len(page.Items),
				"page_start":    page.StartIndex,
				"page_total":    page.Total,
				"page_has_more": page.HasMoreBefore,
				"prev_start":    prevStart,
				"loaded_start":  cur.docLoadedStart,
				"has_more":      cur.docHasMoreBefore,
				"next_first":    first,
				"next_last":     last,
			})
			cur.touchItems()
			a.mirrorActive(cur)
			a.pruneChatRowState()
			if chatID == a.activeChatID {
				a.publishUI()
			}
		})
	}()
}

func (a *App) loadChatThroughIndex(chatID string, targetIndex int, onReady func()) {
	c := a.chatByID(chatID)
	if c == nil {
		return
	}
	if targetIndex < 0 || !c.docHasMoreBefore || c.docLoadedStart <= targetIndex || a.localDocs == nil {
		if onReady != nil {
			onReady()
		}
		return
	}
	if c.docLoadingOlder {
		return
	}
	c.docLoadingOlder = true
	before := c.docLoadedStart
	gen := c.generation
	pageSeq := c.docPageSeq
	service := a.localDocs
	if chatID == a.activeChatID {
		a.publishUI()
	}
	go func() {
		var pages [][]ChatItem
		curBefore := before
		total := 0
		hasMore := true
		var lastErr error
		for curBefore > targetIndex {
			page, err := service.LoadChatItemsPage(chatID, curBefore, 200)
			if err != nil {
				lastErr = err
				break
			}
			deriveChatDocRows(page.Items)
			if page.Total > total {
				total = page.Total
			}
			if len(page.Items) == 0 || page.StartIndex >= curBefore {
				hasMore = false
				break
			}
			pages = append(pages, page.Items)
			curBefore = page.StartIndex
			hasMore = page.HasMoreBefore && curBefore > 0
			if !hasMore {
				break
			}
		}
		var combined []ChatItem
		for i := len(pages) - 1; i >= 0; i-- {
			combined = append(combined, pages[i]...)
		}
		a.submit(func() {
			cur := a.chatByID(chatID)
			if cur == nil || cur.generation != gen || cur.docPageSeq != pageSeq {
				logChatDiag("chat.load_through.stale", map[string]any{
					"chat_id":      chatID,
					"target_index": targetIndex,
					"before":       before,
					"combined_len": len(combined),
					"err":          lastErr,
				})
				return
			}
			cur.docLoadingOlder = false
			prevLen := len(cur.items)
			if lastErr == nil && len(combined) > 0 {
				origin := a.chatFileOriginFor(cur)
				for i := range combined {
					combined[i].FileOrigin = origin
				}
				cur.items = prependOlderDocRows(combined, cur.items)
				if total > cur.docTotal {
					cur.docTotal = total
				}
				if curBefore < cur.docLoadedStart {
					cur.docLoadedStart = curBefore
				}
				cur.docHasMoreBefore = hasMore && cur.docLoadedStart > 0
				cur.touchItems()
				a.mirrorActive(cur)
				a.pruneChatRowState()
			}
			first, last := chatItemBounds(cur.items)
			fn := logChatDiag
			if lastErr != nil || len(cur.items) < prevLen || chatDiagDocMismatch(cur) {
				fn = logChatDiagWarn
			}
			fn("chat.load_through", map[string]any{
				"chat_id":      chatID,
				"target_index": targetIndex,
				"before":       before,
				"prev_len":     prevLen,
				"next_len":     len(cur.items),
				"combined_len": len(combined),
				"loaded_start": cur.docLoadedStart,
				"has_more":     cur.docHasMoreBefore,
				"total":        cur.docTotal,
				"next_first":   first,
				"next_last":    last,
				"err":          lastErr,
			})
			if chatID == a.activeChatID {
				a.publishUI()
			}
			if onReady != nil && a.activeChatID == chatID {
				onReady()
			}
		})
	}()
}

func (a *App) refreshChatAuxiliaryDocs(chatID string) {
	if a.localDocs == nil || chatID == "" {
		return
	}
	c := a.chatByID(chatID)
	if c == nil || chatOwnedByTranscript(c) {
		return
	}
	c.docAuxSeq++
	seq := c.docAuxSeq
	gen := c.generation
	service := a.localDocs
	go func() {
		turns, turnsErr := service.ChatTurnSummaries(chatID)
		changes, changesErr := service.ChatFileChanges(chatID)
		a.submit(func() {
			cur := a.chatByID(chatID)
			if cur == nil || cur.generation != gen || cur.docAuxSeq != seq {
				return
			}
			changed := false
			if turnsErr == nil {
				cur.docTurns = turns
				cur.docTurnsLoaded = true
				changed = true
			}
			if changesErr == nil {
				cur.docFileChanges = changes
				cur.docChangesLoaded = true
				changed = true
			}
			if changed && chatID == a.activeChatID {
				if a.agentChangesOpen() {
					a.loadAgentChangeFiles()
				}
				a.publishUI()
			}
		})
	}()
}

func (a *App) chatLoadMoreLabel(c *chatState) string {
	if c == nil {
		return ""
	}
	if c.docLoadingOlder {
		return "正在加载更早消息…"
	}
	if c.docLoadedStart > 0 {
		return fmt.Sprintf("加载更早消息 · 还有 %d 条", c.docLoadedStart)
	}
	return "加载更早消息"
}
