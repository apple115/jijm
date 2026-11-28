package app

import "github.com/egoist/mygo/ui"

func (a *App) applyPendingChatRef() {
	target := a.chatRefPending
	if target == nil {
		return
	}
	a.chatRefPending = nil
	a.openChatRef(*target)
}

func (a *App) openChatRef(target chatRefTarget) {
	chat := a.chatByID(target.Chat)
	if chat == nil {
		return
	}
	a.selectChat(chat.meta.ID)
	if a.activeChatID != chat.meta.ID {
		return
	}
	if chatArchived(chat) {
		a.notify("该对话已归档，可在「归档」中恢复", false)
	}
	if target.Item != "" {
		a.scrollChatToItem(target.Item)
	}
}

func (a *App) scrollChatToItem(itemID string) {
	rows, _ := a.activeChatRowsAndKeys()
	for i, row := range rows {
		if liveRowKey(row.item) == itemID {
			a.chatList.ScrollTo(i, ui.Center)
			return
		}
	}
}
