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

func ChatPreview(items []ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		if preview := chatPreviewText(items[i].Text); preview != "" {
			return preview
		}
	}
	return ""
}

func ChatBoardSummary(items []ChatItem) (preview string, assistantTurns int, lastExecError string, execRunning bool) {
	preview = ChatPreview(items)
	for _, item := range items {
		if item.Kind == ChatAssistant && !item.Subagent {
			assistantTurns++
		}
		if item.Kind == ChatUser && item.ExecState == "running" {
			execRunning = true
		}
		if item.ExecError != "" {
			lastExecError = item.ExecError
		} else if item.ExecState == "done" {
			lastExecError = ""
		}
	}
	return preview, assistantTurns, lastExecError, execRunning
}
