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

// ChatPreview returns the trimmed preview of the latest item carrying text,
// capped at 120 runes without adding an ellipsis.
func ChatPreview(items []ChatItem) string {
	const maxRunes = 120
	for i := len(items) - 1; i >= 0; i-- {
		text := strings.TrimSpace(items[i].Text)
		if text == "" {
			continue
		}
		count := 0
		for offset := range text {
			if count == maxRunes {
				return text[:offset]
			}
			count++
		}
		return text
	}
	return ""
}

// ChatBoardSummary computes the lightweight conversation summary fields used by
// snapshots and workspace boards without retaining the full item slice.
func ChatBoardSummary(items []ChatItem) (preview string, assistantTurns int, lastExecError string) {
	preview = ChatPreview(items)
	for _, item := range items {
		if item.Kind == ChatAssistant && !item.Subagent {
			assistantTurns++
		}
		if item.ExecError != "" {
			lastExecError = item.ExecError
		} else if item.ExecState == "done" {
			lastExecError = ""
		}
	}
	return preview, assistantTurns, lastExecError
}
