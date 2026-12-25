package app

import "strings"

type chatRow struct {
	item    ChatItem
	process []ChatItem

	shown string

	status toolRunStatus
}

type chatListRow struct {
	key             string
	row             chatRow
	stableProcess   bool
	stableAssistant bool
	loadMoreRow     bool
}

func (r chatRow) key() string {
	if len(r.process) > 0 {
		return r.process[0].ID
	}
	return r.item.ID
}

func isTurnProcessCandidate(item ChatItem) bool {
	if item.Kind == ChatTool {
		return true
	}
	return item.Kind == ChatAssistant && !isContextSummary(item.Text, false)
}

var rowItemVisit func(index int)

func noteRowItem(index int) {
	if rowItemVisit != nil {
		rowItemVisit(index)
	}
}

func chatRowsAndKeys(items []ChatItem) (rows []chatRow, keys []string) {
	rows = make([]chatRow, 0, len(items))
	keys = make([]string, 0, len(items))
	noted := -1
	visit := func(idx int) {
		if noted != idx {
			noteRowItem(idx)
			noted = idx
		}
	}
	for i := 0; i < len(items); {

		for i < len(items) {
			visit(i)
			if !items[i].Subagent {
				break
			}
			i++
		}
		if i >= len(items) {
			break
		}
		if !isTurnProcessCandidate(items[i]) {
			rows = append(rows, chatRow{item: items[i]})
			keys = append(keys, items[i].ID)
			i++
			continue
		}

		var seg []ChatItem
		lastTool := -1
		for i < len(items) {
			visit(i)
			if items[i].Subagent {
				i++
				continue
			}
			if !isTurnProcessCandidate(items[i]) {
				break
			}
			if items[i].Kind == ChatTool {
				lastTool = len(seg)
			}
			seg = append(seg, items[i])
			i++
		}
		if lastTool < 0 {
			for _, it := range seg {
				rows = append(rows, chatRow{item: it})
				keys = append(keys, it.ID)
			}
			continue
		}
		proc := seg[:lastTool+1]
		var status toolRunStatus
		for _, step := range proc {
			if step.Kind == ChatTool {
				status.add(step)
			}
		}
		rows = append(rows, chatRow{process: proc, status: status})
		keys = append(keys, proc[0].ID)
		for _, it := range seg[lastTool+1:] {
			rows = append(rows, chatRow{item: it})
			keys = append(keys, it.ID)
		}
	}
	return rows, keys
}

type chatRowsMemo struct {
	rev   int
	valid bool
	rows  []chatRow
	keys  []string
}

func (c *chatState) touchItems() {
	c.itemsRev++
}

func (c *chatState) rowsAndKeys() ([]chatRow, []string) {
	if !c.rowsMemo.valid || c.rowsMemo.rev != c.itemsRev {
		c.rowsMemo.rows, c.rowsMemo.keys = chatRowsAndKeys(c.items)
		c.rowsMemo.rev = c.itemsRev
		c.rowsMemo.valid = true
	}
	return c.rowsMemo.rows, c.rowsMemo.keys
}

func (a *App) activeChatRowsAndKeys() ([]chatRow, []string) {
	if c := a.active(); c != nil && sameChatItems(a.chat, c.items) {
		return c.rowsAndKeys()
	}
	return chatRowsAndKeys(a.chat)
}

func sameChatItems(a, b []ChatItem) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

func chatRowKey(items []ChatItem, index int) string {
	row := 0
	for i := 0; i < len(items); {
		for i < len(items) && items[i].Subagent {
			i++
		}
		if i >= len(items) {
			return ""
		}
		if !isTurnProcessCandidate(items[i]) {
			if row == index {
				return items[i].ID
			}
			row++
			i++
			continue
		}
		firstID := items[i].ID
		var segIDs []string
		lastTool := -1
		for i < len(items) {
			if items[i].Subagent {
				i++
				continue
			}
			if !isTurnProcessCandidate(items[i]) {
				break
			}
			if items[i].Kind == ChatTool {
				lastTool = len(segIDs)
			}
			segIDs = append(segIDs, items[i].ID)
			i++
		}
		if lastTool < 0 {
			for _, id := range segIDs {
				if row == index {
					return id
				}
				row++
			}
			continue
		}
		if row == index {
			return firstID
		}
		row++
		for _, id := range segIDs[lastTool+1:] {
			if row == index {
				return id
			}
			row++
		}
	}
	return ""
}

type toolRunStatus struct {
	running bool
	failed  bool
	unknown bool
}

func (s *toolRunStatus) add(tool ChatItem) {
	if tool.ToolDone {
		if !tool.ToolOK {
			s.failed = true
		}
		return
	}
	if tool.ToolUnknown {
		s.unknown = true
		return
	}
	s.running = true
}

func collectChatFoldKeys(items []ChatItem, rows []chatRow, dst map[string]bool) {
	for i := range items {
		item := &items[i]
		if !item.Subagent && (item.Kind == ChatTool || isContextSummary(item.Text, false)) {
			dst[item.ID] = true
		}
		if !item.Subagent && item.Kind == ChatUser && item.Text != "" {
			dst[chatUserFoldKey(*item)] = true
		}
	}
	for i := range rows {
		if len(rows[i].process) > 0 {
			k := rows[i].key()
			dst["proc:"+k] = true
			dst["proc-more:"+k] = true
			dst["proc-failed:"+k] = true
		}
	}
}

func chatFoldKeys(items []ChatItem) map[string]bool {
	keys := make(map[string]bool)
	rows, _ := chatRowsAndKeys(items)
	collectChatFoldKeys(items, rows, keys)
	return keys
}

func collectAssistantItemKeys(items []ChatItem, dst map[string]bool) {
	for i := range items {
		if items[i].Kind == ChatAssistant && !items[i].Subagent {
			dst[items[i].ID] = true
		}
	}
}

func (a *App) pruneChatRowState() {
	hasParts := false
	for _, c := range a.chats {
		if len(c.textParts) > 0 {
			hasParts = true
			break
		}
	}
	needFolds := len(a.toolGroups) > 0
	needAssistant := len(a.fileMore) > 0 || len(a.mobileUI.chatChangeOpen) > 0 || hasParts
	if !needFolds && !needAssistant {
		return
	}
	active := a.chatByID(a.activeChatID)
	activeCovered := active != nil && sameChatItems(a.chat, active.items)
	if needFolds {
		liveFolds := make(map[string]bool)
		if !activeCovered && len(a.chat) > 0 {
			rows, _ := chatRowsAndKeys(a.chat)
			collectChatFoldKeys(a.chat, rows, liveFolds)
		}
		for _, c := range a.chats {
			if len(c.items) == 0 {
				continue
			}
			rows, _ := c.rowsAndKeys()
			collectChatFoldKeys(c.items, rows, liveFolds)
		}
		for key := range a.toolGroups {
			if !liveFolds[key] {
				a.forgetToolFold(key)
			}
		}
	}
	if needAssistant {
		liveAssistant := make(map[string]bool)
		if !activeCovered && len(a.chat) > 0 {
			collectAssistantItemKeys(a.chat, liveAssistant)
		}
		for _, c := range a.chats {
			if len(c.items) == 0 {
				continue
			}
			collectAssistantItemKeys(c.items, liveAssistant)
		}
		for key := range a.fileMore {
			if !liveAssistant[key] {
				delete(a.fileMore, key)
			}
		}
		for rowKey := range a.mobileUI.chatChangeOpen {
			parts := strings.Split(rowKey, "\x00")
			if len(parts) < 2 || !liveAssistant[parts[1]] {
				delete(a.mobileUI.chatChangeOpen, rowKey)
			}
		}
		for _, c := range a.chats {
			for id := range c.textParts {
				if !liveAssistant[id] {
					delete(c.textParts, id)
				}
			}
		}
	}
}
