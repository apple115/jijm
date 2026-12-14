package core

import (
	"strings"

	"jijm/internal/doc"
)

// DocRowPrefix marks a conversation row that came from a chat document. It
// keeps a restored row's id from colliding with a live row's id.
const DocRowPrefix = "doc:"

// StreamReplyRowPrefix marks an ephemeral reply row the host streams before
// the reply lands as a chat document item: the engine names each reply as:…,
// and the host keeps the growing text under that id in memory until the final
// text is stored with a 16-hex document id.
const StreamReplyRowPrefix = "as:"

// IsStreamReplyID reports whether a wire or row id names an ephemeral in-flight
// streamed reply rather than a persisted document row.
func IsStreamReplyID(id string) bool {
	return strings.HasPrefix(id, StreamReplyRowPrefix)
}

// DocItemText materializes an item, preferring the LWW override a rewrite
// wrote over the append-only chunks it supersedes.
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

// TruncateRunes keeps at most limit runes.
func TruncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit])
}

// CloneVV copies a version vector, so a caller that hands it to a doc write
// or over the wire never aliases the state it was read from.
