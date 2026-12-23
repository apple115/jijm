package app

import "strings"

// chatRow is one row of the conversation list: either a single item or a
// turn's execution process (interleaved narration and tool calls up to the
// turn's last tool call) shown inline. Boundary kinds
// (user messages, notices, permissions, run cards, context summaries) and a
// turn's final assistant reply always stand on their own row.
type chatRow struct {
	item    ChatItem
	process []ChatItem
	// shown is the paced text the row shows while its block streams.
	shown string
	// status is a process window's header state, gathered while the row is
	// built. The header reads it rather than walking the steps again.
	status toolRunStatus
}

// chatListRow is what the transcript's virtual list keeps stable between
// updates. A process row leaves its data out when the view can read it live
// through chatRows; every other row (and bot transcript rows, whose layout
// depends on their neighbours) carries the full chatRow snapshot.
type chatListRow struct {
	key           string
	row           chatRow
	stableProcess bool
}

// A process row keeps its first step's key as new steps arrive.
func (r chatRow) key() string {
	if len(r.process) > 0 {
		return r.process[0].ID
	}
	return r.item.ID
}

// isTurnProcessCandidate reports whether item can belong to a turn's process
// window: tool calls and ordinary assistant narration. Context summaries,
// user turns, notices, permissions and run cards always stand alone.
func isTurnProcessCandidate(item ChatItem) bool {
	if item.Kind == ChatTool {
		return true
	}
	return item.Kind == ChatAssistant && !isContextSummary(item.Text, false)
}

// rowItemVisit is a test seam: chatRowsAndKeys reports each item index it
// looks at, so a test can prove the frame pass reads every item once.
// Production leaves it nil, which costs one nil check per item.
var rowItemVisit func(index int)

func noteRowItem(index int) {
	if rowItemVisit != nil {
		rowItemVisit(index)
	}
}

// chatRowsAndKeys maps the conversation onto list rows and their list keys
// in one pass. A List asks for a row's key again as it lays out, and
// searches for its anchor by key after rows change, up to a thousand
// probes; answering from a slice built once comes from the per-chat memo
// (rowsAndKeys) and keeps each of those lookups O(1) instead of recounting
// rows from the start. A row's key is its item's ID, or a group's first
// call, as chatRow.key reports.
func chatRowsAndKeys(items []ChatItem) (rows []chatRow, keys []string) {
	rows = make([]chatRow, 0, len(items))
	keys = make([]string, 0, len(items))
	noted := -1 // the index the previous scan already looked at
	visit := func(idx int) {
		if noted != idx {
			noteRowItem(idx)
			noted = idx
		}
	}
	for i := 0; i < len(items); {
		// A subagent row stays in the chat and its document but never
		// becomes a conversation row, so the view and its search skip it.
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
		// Scan one contiguous segment of tool calls and ordinary assistant
		// messages (ignoring subagent items in between). If the segment
		// contains any tool call, everything up to and including the last
		// tool call becomes one turn-process window; trailing assistant
		// messages stay normal final-reply rows.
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

// chatRowsMemo caches one chat's list rows and keys until itemsRev moves.
// Long conversations would otherwise rebuild and reallocate both on every
// frame while the List draws only the visible rows.
type chatRowsMemo struct {
	rev   int
	valid bool
	rows  []chatRow
	keys  []string
}

// touchItems marks this chat's rows stale. Every place that appends an
// item or changes a field a row renders (text, tool state, undelivered
// mark) calls it; a mutation missed here would leave a frame drawing the
// old row.
func (c *chatState) touchItems() {
	c.itemsRev++
}

// rowsAndKeys returns this chat's rows and list keys, rebuilding them only
// when items changed since the last call. The slices are read-only for
// callers: the view draws from them, and later frames keep using them.
func (c *chatState) rowsAndKeys() ([]chatRow, []string) {
	if !c.rowsMemo.valid || c.rowsMemo.rev != c.itemsRev {
		c.rowsMemo.rows, c.rowsMemo.keys = chatRowsAndKeys(c.items)
		c.rowsMemo.rev = c.itemsRev
		c.rowsMemo.valid = true
	}
	return c.rowsMemo.rows, c.rowsMemo.keys
}

// activeChatRowsAndKeys returns the rows and keys for the conversation the
// frame draws. a.chat is normally the active chat's item slice, so the
// memo applies; a view assembled directly (a test setting a.chat, or a
// chat that has not mirrored yet) falls back to a fresh pass.
func (a *App) activeChatRowsAndKeys() ([]chatRow, []string) {
	if c := a.active(); c != nil && sameChatItems(a.chat, c.items) {
		return c.rowsAndKeys()
	}
	return chatRowsAndKeys(a.chat)
}

// sameChatItems reports whether two slices are the same conversation
// storage: the same length and backing array. Content equality is not
// needed; a chat's items are only ever replaced or appended through
// mirrorActive, and in-place edits bump itemsRev.
func sameChatItems(a, b []ChatItem) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

// chatRowKey returns the key of the row at index without building the
// whole list. It follows the same grouping rule as chatRows, and is the
// reference chatRowsAndKeys' keys are checked against. The List's Key
// starts here, before the first frame installs its per-frame keys.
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

// toolRunStatus gathers a folded group's state while its row is built.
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

// chatFoldKeys returns item IDs that can own a transcript fold or process window.
func chatFoldKeys(items []ChatItem) map[string]bool {
	keys := make(map[string]bool)
	for _, item := range items {
		if !item.Subagent && (item.Kind == ChatTool || isContextSummary(item.Text, false)) {
			keys[item.ID] = true
		}
		if !item.Subagent && item.Kind == ChatUser && item.Text != "" {
			keys[chatUserFoldKey(item)] = true
		}
	}
	rows, _ := chatRowsAndKeys(items)
	for _, row := range rows {
		if len(row.process) > 0 {
			keys["proc:"+row.key()] = true
			keys["proc-more:"+row.key()] = true
			keys["proc-failed:"+row.key()] = true
		}
	}
	return keys
}

// assistantItemKeys returns the IDs of items' assistant rows. It is used to
// drop expanded file-list states for rows that no longer exist.
func assistantItemKeys(items []ChatItem) map[string]bool {
	keys := make(map[string]bool)
	for _, item := range items {
		if item.Kind == ChatAssistant && !item.Subagent {
			keys[item.ID] = true
		}
	}
	return keys
}

// pruneChatRowState drops row state for keys no chat's rows own any more:
// transcript folds and expanded assistant file lists. It looks across
// every chat so switching tabs keeps each row's state.
func (a *App) pruneChatRowState() {
	hasParts := false
	for _, c := range a.chats {
		if len(c.textParts) > 0 {
			hasParts = true
			break
		}
	}
	if len(a.toolGroups) == 0 && len(a.fileMore) == 0 && len(a.mobileUI.chatChangeOpen) == 0 && !hasParts {
		return
	}
	liveFolds := chatFoldKeys(a.chat)
	liveAssistant := assistantItemKeys(a.chat)
	for _, c := range a.chats {
		for key := range chatFoldKeys(c.items) {
			liveFolds[key] = true
		}
		for key := range assistantItemKeys(c.items) {
			liveAssistant[key] = true
		}
	}
	for key := range a.toolGroups {
		if !liveFolds[key] {
			a.forgetToolFold(key)
		}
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
