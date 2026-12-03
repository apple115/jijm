package core

import "strings"

func LastAssistantText(items []ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Kind == ChatUser {
			return ""
		}
		if item.Kind == ChatAssistant && !item.Subagent {
			if text := strings.TrimSpace(item.Text); text != "" {
				return text
			}
		}
	}
	return ""
}
