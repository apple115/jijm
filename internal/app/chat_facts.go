package app

import (
	"strings"

	"jijm/internal/hostcore"
)

type chatFacts struct {
	rev                  int
	valid                bool
	pending              ChatItem
	hasPending           bool
	pendingIsQuestion    bool
	pendingQuestion      ChatItem
	hasPendingQuestion   bool
	hasPendingApproval   bool
	pendingPermission    ChatItem
	hasPendingPermission bool
	turns                int
	lastUserPrompt       string
	boardError           string
	previewReady         bool
	preview              string
	latestAssistantReady bool
	latestAssistantText  string
}

func (c *chatState) cachedPreview() string {
	f := c.itemFacts()
	if !f.previewReady {
		f.preview = strings.TrimSpace(hostcore.ChatPreview(c.items))
		f.previewReady = true
	}
	return f.preview
}

func (c *chatState) cachedLatestAssistantText() string {
	f := c.itemFacts()
	if f.latestAssistantReady {
		return f.latestAssistantText
	}
	lastUser := -1
	for i, item := range c.items {
		if item.Kind == ChatUser {
			lastUser = i
		}
	}
	for i := len(c.items) - 1; i > lastUser; i-- {
		item := c.items[i]
		if item.Kind != ChatAssistant || item.Subagent || strings.TrimSpace(item.Text) == "" {
			continue
		}
		if text := activityPreviewText(hostcore.ChatPreview(c.items[:i+1])); text != "" {
			f.latestAssistantText = text
		} else {
			f.latestAssistantText = activityPreviewText(item.Text)
		}
		break
	}
	f.latestAssistantReady = true
	return f.latestAssistantText
}

func (c *chatState) itemFacts() *chatFacts {
	f := &c.facts
	if f.valid && f.rev == c.itemsRev {
		return f
	}
	*f = chatFacts{rev: c.itemsRev, valid: true}
	for i := range c.items {
		item := &c.items[i]
		if item.Kind == ChatUser {
			f.turns++
			if strings.TrimSpace(item.Text) != "" {
				f.lastUserPrompt = item.Text
			}
		}
		if item.Kind == ChatPermission && item.PermissionState == permissionPending {
			if !f.hasPending {
				f.pending = *item
				f.hasPending = true
				f.pendingIsQuestion = len(item.Questions) > 0
			}
			if len(item.Questions) > 0 {
				if !f.hasPendingQuestion {
					f.pendingQuestion = *item
					f.hasPendingQuestion = true
				}
			} else {
				f.hasPendingApproval = true
				if !f.hasPendingPermission {
					f.pendingPermission = *item
					f.hasPendingPermission = true
				}
			}
		}
		if item.Kind == ChatNotice && item.IsErr {
			f.boardError = strings.TrimSpace(item.Text)
		}
	}
	return f
}
