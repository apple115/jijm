package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

type chatRefScroll struct {
	Chat  string
	Item  string
	Tries int
}

const chatRefScrollTries = 600

func (a *App) applyPendingChatRef() {
	target := a.chatRefPending
	if target == nil {
		return
	}
	a.chatRefPending = nil
	a.openChatRef(*target)
}

func (a *App) applyPendingChatRefScroll() {
	pending := a.chatRefScroll
	if pending == nil {
		return
	}
	if a.activeChatID != pending.Chat || pending.Tries <= 0 {
		a.chatRefScroll = nil
		return
	}
	pending.Tries--
	if a.scrollChatToItem(pending.Item) {
		a.chatRefScroll = nil
	}
}

func (a *App) openChatRef(target chatRefTarget) {
	chat := a.chatByID(target.Chat)
	if chat == nil {
		return
	}
	// A source link followed from the whiteboard opens the visit layer rather
	// than switching the rail shell's page behind it. A link into another
	// project switches the visible project first.
	if a.whiteboard.active {
		if projectID := strings.TrimSpace(chat.meta.ProjectID); projectID != "" &&
			projectID != a.whiteboardProjectID() {
			a.switchWhiteboardProject(projectID)
		}
		if a.openWhiteboardVisit(chat.meta.ID, target.Item) {
			return
		}
	}
	a.openChatInWorkbench(chat.meta.ID)
	if a.activeChatID != chat.meta.ID {
		return
	}
	if target.Item == "" {
		a.chatRefScroll = nil
		return
	}
	a.chatRefScroll = &chatRefScroll{Chat: chat.meta.ID, Item: target.Item, Tries: chatRefScrollTries}
	a.applyPendingChatRefScroll()
}

func (a *App) scrollChatToItem(itemID string) bool {
	rows, _ := a.activeChatRowsAndKeys()
	for i, row := range rows {
		if chatRefRowMatches(row, itemID) {
			a.chatList.ScrollTo(i, ui.Center)
			return true
		}
	}
	return false
}

func chatRefRowMatches(row chatRow, itemID string) bool {
	if chatRefItemMatches(row.item, itemID) {
		return true
	}
	for _, tool := range row.tools {
		if chatRefItemMatches(tool, itemID) {
			return true
		}
	}
	return false
}

func chatRefItemMatches(item ChatItem, itemID string) bool {
	return item.ID == itemID || liveRowKey(item) == itemID || docRowPrefix+item.DocID == itemID
}
