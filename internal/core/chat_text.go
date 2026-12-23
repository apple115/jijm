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
// execRunning is the durable half of "is this chat running": a user item a
// host (this one or the one the chat is bound to) marked running. It is the
// only running signal that survives a host restart or lives on another host,
// so boards union it with the local live state instead of replacing it.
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
