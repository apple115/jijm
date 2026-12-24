package app

import (
	"jijm/internal/hostcore"
	"strings"
)

func workbenchChatPreview(chat *chatState) string {
	if chat != nil {
		if text := strings.TrimSpace(hostcore.ChatPreview(chat.items)); text != "" {
			return text
		}
	}
	return "No messages yet"
}
