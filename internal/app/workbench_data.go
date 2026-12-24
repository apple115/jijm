package app

import (
	"jijm/internal/hostcore"
	"strings"
)

// workbenchChatPreview is the newest message shown by the hover card and
// matched by history search. A chat with no text yet keeps the card's
// preview area with a placeholder instead of collapsing it.
func workbenchChatPreview(chat *chatState) string {
	if chat != nil {
		if text := strings.TrimSpace(hostcore.ChatPreview(chat.items)); text != "" {
			return text
		}
	}
	return "No messages yet"
}
