package app

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"jijm/internal/doc"
)

// BotHistoryRows returns the searchable projection of every chat this bot owns
// in one project: its own bot chat and the work chats it opened. It reads the
// chat documents, which are the authoritative copy of the conversation, so it
// needs no second index and no transcript read.
//
// Scope rules, all deliberate:
//   - a chat bound to another bot, or a person's own chat, is never included;
//   - a row a subagent produced is left out, exactly as the transcript replay
//     dropped sidechain lines;
//   - run cards and permission cards are not conversation content;
//   - a damaged chat document is skipped instead of failing the whole search,
//     so one bad chat cannot take the tool down.
//
// The caller owns the result and may search it off the UI thread: this method
// copies everything it needs while holding the service lock and returns plain
// data.
func (s *localDocsService) BotHistoryRows(projectID, botID string) ([]botHistoryRow, error) {
	projectID = strings.TrimSpace(projectID)
	botID = strings.TrimSpace(botID)
	if projectID == "" || botID == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errLocalDocsClosed
	}
	ids := make([]string, 0, len(s.workspace.Chats))
	for id, meta := range s.workspace.Chats {
		if meta == nil || meta.Deleted {
			continue
		}
		if strings.TrimSpace(meta.ProjectID) != projectID {
			continue
		}
		if strings.TrimSpace(meta.BotID) != botID {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	sort.Strings(ids)
	var rows []botHistoryRow
	for _, id := range ids {
		chat, err := s.chatDocLocked(id)
		if err != nil {
			continue
		}
		rows = append(rows, botHistoryRowsFromDoc(id, chat)...)
	}
	return rows, nil
}

// botHistoryRowsFromDoc projects one chat document into searchable rows, in the
// document's own event order: (HLC, author, id), the order the conversation
// view uses.
func botHistoryRowsFromDoc(chatID string, chat *doc.ChatDoc) []botHistoryRow {
	if chat == nil || len(chat.Items) == 0 {
		return nil
	}
	items := make([]*doc.Item, 0, len(chat.Items))
	for _, item := range chat.Items {
		if item != nil {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if cmp := items[i].HLC.Compare(items[j].HLC); cmp != 0 {
			return cmp < 0
		}
		if items[i].Author != items[j].Author {
			return items[i].Author < items[j].Author
		}
		return items[i].ID < items[j].ID
	})
	rows := make([]botHistoryRow, 0, len(items))
	for _, item := range items {
		row, ok := botHistoryRowFromDoc(chatID, item, len(rows))
		if ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// botHistoryRowFromDoc maps one document item onto its searchable projection.
// seq is the row's position among the searchable rows, so a hit can be sorted
// against its neighbours in the same chat.
func botHistoryRowFromDoc(chatID string, item *doc.Item, seq int) (botHistoryRow, bool) {
	if item == nil {
		return botHistoryRow{}, false
	}
	if subagent, _ := docBoolField(item, "subagent"); subagent {
		return botHistoryRow{}, false
	}
	row := botHistoryRow{ChatID: chatID, ItemID: docRowPrefix + item.ID, Seq: seq}
	if item.CreatedMS != 0 {
		row.Time = time.UnixMilli(item.CreatedMS)
	}
	switch ChatKind(item.Kind) {
	case ChatUser:
		row.Role, row.Text = string(ChatUser), docItemText(item)
	case ChatAssistant:
		row.Role, row.Text = string(ChatAssistant), docItemText(item)
	case ChatTool:
		row.Role = "tool"
		row.Tools = botHistoryToolCall(item)
		row.Output = botHistoryTruncateOutput(docStringFieldOr(item, "tool_summary"))
	default:
		return botHistoryRow{}, false
	}
	if row.Text == "" && row.Tools == "" && row.Output == "" {
		return botHistoryRow{}, false
	}
	return row, true
}

// botHistoryToolCall is a tool row's call projection: the tool's name and its
// input, in the shape the index stored ("Bash {"command":…}"). The raw input is
// preferred over the shortened detail, because the index kept the whole input
// and a search for a path must still find it.
func botHistoryToolCall(item *doc.Item) string {
	name, _ := docStringField(item, "tool_name")
	input := docJSONField(item, "tool_input")
	if input == "" {
		input, _ = docStringField(item, "tool_detail")
	}
	input = truncateRunes(input, botHistoryToolsFieldMaxRunes)
	switch {
	case name == "" && input == "":
		return ""
	case input == "":
		return name
	case name == "":
		return input
	}
	return name + " " + input
}

// docStringFieldOr reads one string field, treating an absent or mistyped one
// as empty.
func docStringFieldOr(item *doc.Item, name string) string {
	value, _ := docStringField(item, name)
	return value
}

// docJSONField renders one document field back to JSON text. Tool inputs are
// stored decoded, so a search needs them re-encoded to match on their contents.
func docJSONField(item *doc.Item, name string) string {
	if item == nil {
		return ""
	}
	field, ok := item.Fields[name]
	if !ok || field.Value == nil {
		return ""
	}
	if text, ok := field.Value.(string); ok {
		return strings.TrimSpace(text)
	}
	raw, err := json.Marshal(field.Value)
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(raw))
	if text == "null" || text == `""` || text == "{}" || text == "[]" {
		return ""
	}
	return text
}
