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

// ChatPreview returns the plain-text preview of the latest item carrying
// visible text, capped at 120 runes without adding an ellipsis. Markdown
// markers are removed so list rows never show source syntax.
func ChatPreview(items []ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		if preview := chatPreviewText(items[i].Text); preview != "" {
			return preview
		}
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
