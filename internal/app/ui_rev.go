package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

type uiContext = ui.Context

func (a *App) initUIRev() {
	if a.uiRev == nil {
		a.uiRev = ui.NewStore[uint64](0)
	}
}

func (a *App) publishUI() {
	a.syncLiveGit()
	a.initUIRev()
	a.uiRev.Update(func(v *uint64) { *v++ })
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
	sig := fmt.Sprint(a.cfg.Theme, a.cfg.Sizes, a.fontFamily(fontInterface))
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

	listRows := make([]chatListRow, len(rows))
	for i, row := range rows {
		if len(row.process) > 0 {
			listRows[i] = chatListRow{key: row.key(), stableProcess: true}
			continue
		}
		listRows[i] = chatListRow{key: row.key(), row: row}
	}
	a.chatListRows.Set(listRows)
}

func (a *App) uiPublishWhile(cond func() bool) {
	ui.OnFrame(func(ui.Frame) bool {
		if !cond() {
			return false
		}
		a.publishUI()
		return true
	})
}
