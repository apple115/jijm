package app

import (
	"github.com/egoist/mygo/ui"
)

type uiContext = ui.Context

type themeSignature struct {
	theme string
	sizes textSizePreferences
	font  string
}

func (a *App) initUIRev() {
	if a.uiRev == nil {
		a.uiRev = ui.NewStore[uint64](0)
	}
}

func (a *App) uiRevStore() *ui.Store[uint64] {
	a.initUIRev()
	return a.uiRev
}

func (a *App) publishUI() {
	a.syncLiveGit()
	a.syncUIBlockActiveChat()
	if !a.inDesktopHousekeep {
		a.syncBindings()
		a.syncFolds()
		a.viewSerial++
	}
	a.publishCount++
	a.initUIRev()
	a.uiRev.Update(func(v *uint64) { *v++ })
	if !a.inDesktopHousekeep {
		a.wakeHousekeepingDeferred()
	}
}

func sel[T comparable](a *App, fn func() T) *ui.Memo[T] {
	a.initUIRev()
	return a.uiRev.Select(func(*uint64) T { return fn() })
}

func selFunc[T any](a *App, fn func() T, equal func(a, b T) bool) *ui.Memo[T] {
	a.initUIRev()
	return a.uiRev.SelectFunc(func(*uint64) T { return fn() }, equal)
}

func (a *App) applyThemeIfChanged() {
	sig := themeSignature{theme: a.cfg.Theme, sizes: a.cfg.Sizes, font: a.fontFamily(fontInterface)}
	if sig == a.themeSig {
		return
	}
	a.themeSig = sig
	a.applyTheme()
}

func (a *App) chatListRowOffset() int {
	if a.activeBotChat() != nil {
		return 0
	}
	if c := a.active(); c != nil && c.docHasMoreBefore {
		return 1
	}
	return 0
}

func (a *App) chatListIndexForRow(rowIndex int) int {
	return rowIndex + a.chatListRowOffset()
}

func (a *App) publishChatRows() {
	if c := a.active(); c != nil && sameChatItems(a.chat, c.items) {
		if a.chatRowsChat == c.meta.ID && a.chatRowsRev == c.itemsRev {
			return
		}
		a.chatRowsChat, a.chatRowsRev = c.meta.ID, c.itemsRev
	}
	rows, _ := a.activeChatRowsAndKeys()
	a.chatRows.Set(rows)

	isBot := a.activeBotChat() != nil
	hasLoadMore := !isBot && a.chatListRowOffset() > 0
	extra := 0
	if hasLoadMore {
		extra = 1
	}
	listRows := make([]chatListRow, 0, len(rows)+extra)
	if hasLoadMore {
		listRows = append(listRows, chatListRow{
			key:         "chat-load-more:" + a.activeChatID,
			loadMoreRow: true,
		})
	}
	for _, row := range rows {
		if len(row.process) > 0 {
			listRows = append(listRows, chatListRow{key: row.key(), stableProcess: true})
			continue
		}
		if !isBot && row.item.Kind == ChatAssistant && !isContextSummary(row.item.Text, false) && a.chatStreamDone(row.item) != nil {
			listRows = append(listRows, chatListRow{key: row.key(), stableAssistant: true})
			continue
		}
		listRows = append(listRows, chatListRow{key: row.key(), row: row})
	}
	a.chatListRows.Set(listRows)
	if c := a.active(); c != nil && sameChatItems(a.chat, c.items) && chatDiagDocMismatch(c) {
		first, last := chatItemBounds(c.items)
		logChatDiagWarn("chat.list_rows_mismatch", map[string]any{
			"chat_id":      c.meta.ID,
			"items_len":    len(c.items),
			"rows_len":     len(rows),
			"list_rows":    len(listRows),
			"doc_total":    c.docTotal,
			"loaded_start": c.docLoadedStart,
			"has_more":     c.docHasMoreBefore,
			"follow_end":   a.chatFollowEnd,
			"first":        first,
			"last":         last,
		})
	}
}
