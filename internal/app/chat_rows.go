package app

// chatRow is one row of the conversation list: either a single item or a
// run of consecutive tool calls folded under one header. Other kinds never
// join a run, so a person's message, the orchestrator's text, a notice, or
// a run card always stands on its own row.
type chatRow struct {
	item  ChatItem
	tools []ChatItem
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
	rows := make([]chatRow, 0, len(items))
	for i := 0; i < len(items); {
		if items[i].Kind != ChatTool {
			rows = append(rows, chatRow{item: items[i]})
			i++
			continue
		}
		j := i + 1
		for j < len(items) && items[j].Kind == ChatTool {
			j++
		}
		if j-i == 1 {
			rows = append(rows, chatRow{item: items[i]})
		} else {
			rows = append(rows, chatRow{tools: items[i:j]})
		}
		i = j
	}
	return rows
}

// chatRowKey returns the key of the row at index without building the
// whole list. It follows the same grouping rule as chatRows.
func chatRowKey(items []ChatItem, index int) string {
	row := 0
	for i := 0; i < len(items); {
		start := i
		if items[i].Kind == ChatTool {
			i++
			for i < len(items) && items[i].Kind == ChatTool {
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

// toolGroupStatus is the header glyph's meaning. A failure anywhere wins,
// then a call still running, then an unknown replayed call, and only a
// fully successful group reads as success. Looking at every call keeps a
// failure visible even when a later call is still working.
func toolGroupStatus(tools []ChatItem) (running, failed, unknown bool) {
	anyRunning := false
	anyUnknown := false
	for _, tool := range tools {
		if tool.ToolDone {
			if !tool.ToolOK {
				return false, true, false
			}
			continue
		}
		if tool.ToolUnknown {
			anyUnknown = true
			continue
		}
		anyRunning = true
	}
	if anyRunning {
		return true, false, false
	}
	return false, false, anyUnknown
}

// toolGroupKeys returns the keys of every folded group in items, following
// chatRows' grouping rule. It is used to drop open states for groups whose
// rows no longer exist.
func toolGroupKeys(items []ChatItem) map[string]bool {
	keys := make(map[string]bool)
	for i := 0; i < len(items); {
		if items[i].Kind != ChatTool {
			i++
			continue
		}
		j := i + 1
		for j < len(items) && items[j].Kind == ChatTool {
			j++
		}
		if j-i > 1 {
			keys[items[i].ID] = true
		}
		i = j
	}
	return keys
}

// pruneToolGroups drops open states for keys no chat's rows own any more.
// It looks across every chat so switching tabs keeps each group's state.
func (a *App) pruneToolGroups() {
	if len(a.toolGroups) == 0 {
		return
	}
	live := toolGroupKeys(a.chat)
	for _, c := range a.chats {
		for key := range toolGroupKeys(c.items) {
			live[key] = true
		}
	}
	for key := range a.toolGroups {
		if !live[key] {
			delete(a.toolGroups, key)
		}
	}
}
