package app

import (
	"strings"
	"time"

	"jijm/internal/hostcore"
	"jijm/internal/i18n"
)

const chatRowRecentWindow = time.Hour

// line follows its tools and narration as they arrive. A chat with nothing

func chatRowSubtitle(chat *chatState, activity chatRowActivity, run Run, now time.Time) (label, text string) {
	if chat == nil {
		return "", ""
	}
	facts := chat.itemFacts()
	switch activity {
	case chatRowQuestion:
		if facts.hasPendingQuestion {
			text = activityPreviewText(questionSummary(facts.pendingQuestion.Questions))
		}
		return i18n.T("Needs your answer", "需要你回答"), text
	case chatRowApproval:
		if facts.hasPendingPermission {
			text = activityPreviewText(firstChatRowText(facts.pendingPermission.ToolDetail, facts.pendingPermission.ToolName))
		}
		return i18n.T("Waiting for approval", "等待批准"), text
	case chatRowBlocked:
		return i18n.T("Worker blocked", "worker 被阻塞"), activityPreviewText(runDetail(run))
	case chatRowError:
		return i18n.T("Last run failed", "上次执行出错"), activityPreviewText(facts.boardError)
	case chatRowWorking:
		if tool := runningToolText(chat); tool != "" {
			return i18n.T("Running", "运行中"), tool
		}
		return i18n.T("Running", "运行中"), latestAssistantRowText(chat)
	}
	at := sidebarChatActivity(chat)
	if at.IsZero() || now.Sub(at) >= chatRowRecentWindow {
		return "", ""
	}
	return "", latestAssistantRowText(chat)
}

func firstChatRowText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func runningToolText(chat *chatState) string {
	for i := len(chat.items) - 1; i >= 0; i-- {
		item := chat.items[i]
		if item.Kind != ChatTool || item.Subagent || item.ToolDone {
			continue
		}
		return activityPreviewText(firstChatRowText(item.ToolDetail, item.ToolName))
	}
	return ""
}

func latestAssistantRowText(chat *chatState) string {
	lastUser := -1
	for i, item := range chat.items {
		if item.Kind == ChatUser {
			lastUser = i
		}
	}
	for i := len(chat.items) - 1; i > lastUser; i-- {
		item := chat.items[i]
		if item.Kind != ChatAssistant || item.Subagent || strings.TrimSpace(item.Text) == "" {
			continue
		}
		if text := activityPreviewText(hostcore.ChatPreview(chat.items[:i+1])); text != "" {
			return text
		}
		return activityPreviewText(item.Text)
	}
	return ""
}
