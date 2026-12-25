package app

import s "github.com/egoist/mygo/style"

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
			if a.chatList != nil {
				a.chatList.ScrollTo(a.chatListIndexForRow(i), s.Center)
			}
			return true
		}
	}
	return false
}

func chatRefRowMatches(row chatRow, itemID string) bool {
	if chatRefItemMatches(row.item, itemID) {
		return true
	}
	for _, step := range row.process {
		if chatRefItemMatches(step, itemID) {
			return true
		}
	}
	return false
}

func chatRefItemMatches(item ChatItem, itemID string) bool {
	return item.ID == itemID || liveRowKey(item) == itemID || docRowPrefix+item.DocID == itemID
}
