package app

func workbenchChatPreview(chat *chatState) string {
	if chat != nil {
		if text := chat.cachedPreview(); text != "" {
			return text
		}
	}
	return "No messages yet"
}
