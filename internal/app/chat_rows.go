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
// in one pass. The view rebuilds both every frame because a folded group's
// header changes with its tools. A List asks for a row's key again as it
// lays out, and searches for its anchor by key after rows change, up to a
// thousand probes; answering from a slice built once per frame keeps each
// of those lookups O(1) instead of recounting rows from the start. A row's
// key is its item's ID, or a group's first call, as chatRow.key reports.
func chatRowsAndKeys(items []ChatItem) (rows []chatRow, keys []string) {
	rows = make([]chatRow, 0, len(items))
	keys = make([]string, 0, len(items))
	noted := -1 // the index the previous group scan already looked at
	for i := 0; i < len(items); {
		if noted != i {
			noteRowItem(i)
			noted = i
		}
		start := i
		i++
		var status toolRunStatus
		if items[start].Kind == ChatTool {
			status.add(items[start])
			for i < len(items) {
				noteRowItem(i)
				noted = i
				if items[i].Kind != ChatTool {
					break
				}
				status.add(items[i])
				i++
			}
		}
		if i-start == 1 {
			rows = append(rows, chatRow{item: items[start]})
		} else {
			rows = append(rows, chatRow{tools: items[start:i], status: status})
		}
		keys = append(keys, items[start].ID)
	}
	return rows, keys
}

// chatRowKey returns the key of the row at index without building the
// whole list. It follows the same grouping rule as chatRows, and is the
// reference chatRowsAndKeys' keys are checked against. The List's Key
// starts here, before the first frame installs its per-frame keys.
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
