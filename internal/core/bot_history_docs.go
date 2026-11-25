package core

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"jijm/internal/doc"
)

// BotHistoryRowsFromDoc projects one chat document into searchable rows, in the
// document's own event order: (HLC, author, id), the order the conversation
// view uses.
func BotHistoryRowsFromDoc(chatID string, chat *doc.ChatDoc) []BotHistoryRow {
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
	rows := make([]BotHistoryRow, 0, len(items))
	for _, item := range items {
		row, ok := BotHistoryRowFromDoc(chatID, item, len(rows))
		if ok {
			rows = append(rows, row)
		}
	}
	return rows
}

// BotHistoryRowFromDoc maps one document item onto its searchable projection.
// seq is the row's position among the searchable rows, so a hit can be sorted
// against its neighbours in the same chat.
func BotHistoryRowFromDoc(chatID string, item *doc.Item, seq int) (BotHistoryRow, bool) {
	if item == nil {
		return BotHistoryRow{}, false
	}
	if subagent, _ := DocBoolField(item, "subagent"); subagent {
		return BotHistoryRow{}, false
	}
	row := BotHistoryRow{ChatID: chatID, ItemID: DocRowPrefix + item.ID, Seq: seq}
	if item.CreatedMS != 0 {
		row.Time = time.UnixMilli(item.CreatedMS)
	}
	switch ChatKind(item.Kind) {
	case ChatUser:
		row.Role, row.Text = string(ChatUser), DocItemText(item)
	case ChatAssistant:
		row.Role, row.Text = string(ChatAssistant), DocItemText(item)
	case ChatTool:
		row.Role = "tool"
		row.Tools = BotHistoryToolCall(item)
		row.Output = BotHistoryTruncateOutput(DocStringFieldOr(item, "tool_summary"))
	default:
		return BotHistoryRow{}, false
	}
	if row.Text == "" && row.Tools == "" && row.Output == "" {
		return BotHistoryRow{}, false
	}
	return row, true
}

// BotHistoryToolCall is a tool row's call projection: the tool's name and its
// input, in the shape the index stored ("Bash {"command":…}"). The raw input is
// preferred over the shortened detail, because the index kept the whole input
// and a search for a path must still find it.
func BotHistoryToolCall(item *doc.Item) string {
	name, _ := DocStringField(item, "tool_name")
	input := DocJSONField(item, "tool_input")
	if input == "" {
		input, _ = DocStringField(item, "tool_detail")
	}
	input = TruncateRunes(input, BotHistoryToolsFieldMaxRunes)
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

// DocStringFieldOr reads one string field, treating an absent or mistyped one
// as empty.
func DocStringFieldOr(item *doc.Item, name string) string {
	value, _ := DocStringField(item, name)
	return value
}

// DocJSONField renders one document field back to JSON text. Tool inputs are
// stored decoded, so a search needs them re-encoded to match on their contents.
func DocJSONField(item *doc.Item, name string) string {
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
