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
	listRows := make([]chatListRow, len(rows))
	for i, row := range rows {
		if len(row.process) > 0 {
			listRows[i] = chatListRow{key: row.key(), stableProcess: true}
			continue
		}
		if !isBot && row.item.Kind == ChatAssistant && !isContextSummary(row.item.Text, false) && a.chatStreamDone(row.item) != nil {
			listRows[i] = chatListRow{key: row.key(), stableAssistant: true}
			continue
		}
		listRows[i] = chatListRow{key: row.key(), row: row}
	}
	a.chatListRows.Set(listRows)
}
