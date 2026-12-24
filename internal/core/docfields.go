package core

import (
	"strings"

	"jijm/internal/doc"
)

const DocRowPrefix = "doc:"

const StreamReplyRowPrefix = "as:"

func IsStreamReplyID(id string) bool {
	return strings.HasPrefix(id, StreamReplyRowPrefix)
}

func DocItemText(item *doc.Item) string {
	if field, ok := item.Fields["text_override"]; ok {
		if text, ok := field.Value.(string); ok {
			return text
		}
	}
	return item.MaterializedText()
}

func DocStringField(item *doc.Item, name string) (string, bool) {
	field, ok := item.Fields[name]
	if !ok {
		return "", false
	}
	value, ok := field.Value.(string)
	return value, ok
}

func DocBoolField(item *doc.Item, name string) (bool, bool) {
	field, ok := item.Fields[name]
	if !ok {
		return false, false
	}
	value, ok := field.Value.(bool)
	return value, ok
}

func TruncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit])
}
