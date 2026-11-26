package app

// chatRow is one row of the conversation list: either a single item or a
// run of consecutive tool calls folded under one header. Other kinds never
// join a run, so a person's message, the orchestrator's text, a notice, or
// a run card always stands on its own row.
type chatRow struct {
	item  ChatItem
	tools []ChatItem
	// status is a folded group's header state, gathered while the row is
	// built. The header reads it rather than walking the group again.
	status toolRunStatus
}

// key is the row's identity for the list. A group is keyed by its first
// tool, so its open state survives a chat switch and a history replay.
func (r chatRow) key() string {
	if len(r.tools) > 0 {
		return r.tools[0].ID
	}
	return r.item.ID
}

// chatRows maps the conversation onto list rows. A lone tool call stays a
// normal row; two or more consecutive ones become a group.
func chatRows(items []ChatItem) []chatRow {
	rows, _ := chatRowsAndKeys(items)
	return rows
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
	noted := -1 // the index the previous group scan already looked at
	for i := 0; i < len(items); {
		// A subagent row stays in the chat and its document but never
		// becomes a conversation row, so the view and its search skip it.
		for i < len(items) {
			if noted != i {
				noteRowItem(i)
				noted = i
			}
			if !items[i].Subagent {
				break
			}
			i++
		}
		if i >= len(items) {
			break
		}
		start := i
		i++
		var tools []ChatItem
		if items[start].Kind == ChatTool {
			first := items[start]
			for {
				for i < len(items) {
					if noted != i {
						noteRowItem(i)
						noted = i
					}
					if !items[i].Subagent {
						break
					}
					i++
				}
				if i >= len(items) || items[i].Kind != ChatTool {
					break
				}
				if tools == nil {
					tools = append(tools, first)
				}
				tools = append(tools, items[i])
				i++
			}
		}
		if len(tools) > 0 {
			var status toolRunStatus
			for _, tool := range tools {
				status.add(tool)
			}
			rows = append(rows, chatRow{tools: tools, status: status})
		} else {
			// A lone tool call stays a normal row.
			rows = append(rows, chatRow{item: items[start]})
		}
		keys = append(keys, items[start].ID)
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
	if c.touch != nil {
		c.touch()
	}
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
		start := i
		if items[i].Kind == ChatTool {
			i++
			for {
				for i < len(items) && items[i].Subagent {
					i++
				}
				if i >= len(items) || items[i].Kind != ChatTool {
					break
				}
				i++
			}
		} else {
			i++
		}
		if row == index {
			return items[start].ID
		}
		row++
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

// result is the header glyph's meaning. A failure anywhere wins, then a
// call still running, then an unknown replayed call, and only a fully
// successful group reads as success. Looking at every call keeps a failure
// visible even when a later call is still working.
func (s toolRunStatus) result() (running, failed, unknown bool) {
	switch {
	case s.failed:
		return false, true, false
	case s.running:
		return true, false, false
	default:
		return false, false, s.unknown
	}
}

func toolGroupStatus(tools []ChatItem) (running, failed, unknown bool) {
	var s toolRunStatus
	for _, tool := range tools {
		s.add(tool)
	}
	return s.result()
}

// chatToolKeys returns the keys of every tool row in items: a lone call's
// own id, and a folded group's first id. The open-state map holds both, so
// a cleared conversation drops each one.
func chatToolKeys(items []ChatItem) map[string]bool {
	keys := make(map[string]bool)
	for _, item := range items {
		if item.Kind == ChatTool && !item.Subagent {
			keys[item.ID] = true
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
// folded tool groups and expanded assistant file lists. It looks across
// every chat so switching tabs keeps each row's state.
func (a *App) pruneChatRowState() {
	hasParts := false
	for _, c := range a.chats {
		if len(c.textParts) > 0 {
			hasParts = true
			break
		}
	}
	if len(a.toolGroups) == 0 && len(a.fileMore) == 0 && !hasParts {
		return
	}
	liveTools := chatToolKeys(a.chat)
	liveAssistant := assistantItemKeys(a.chat)
	for _, c := range a.chats {
		for key := range chatToolKeys(c.items) {
			liveTools[key] = true
		}
		for key := range assistantItemKeys(c.items) {
			liveAssistant[key] = true
		}
	}
	for key := range a.toolGroups {
		if !liveTools[key] {
			a.forgetToolFold(key)
		}
	}
	for key := range a.fileMore {
		if !liveAssistant[key] {
			delete(a.fileMore, key)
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
