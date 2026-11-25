package app

import "strings"

type chatFacts struct {
	rev                  int
	orchErr              string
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
}

func (c *chatState) itemFacts() *chatFacts {
	f := &c.facts
	if f.valid && f.rev == c.itemsRev && f.orchErr == c.orchErr {
		return f
	}
	*f = chatFacts{rev: c.itemsRev, orchErr: c.orchErr, valid: true}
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
	if text := strings.TrimSpace(c.orchErr); text != "" {
		f.boardError = text
	}
	return f
}
