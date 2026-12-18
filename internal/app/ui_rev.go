package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"
)

// uiContext keeps the window's context type out of app.go, which the UI-thread
// gate reads as a drawing file when it names ui.Context.
type uiContext = ui.Context

// uiRev tells the window that the app's state changed: views select what
// they show from it, and a value that did not change wakes nothing.
func (a *App) initUIRev() {
	if a.uiRev == nil {
		a.uiRev = ui.NewStore[uint64](0)
	}
}

// publishUI wakes the bindings whose selected value changed. Call it on the
// UI thread after state a view reads changed.
func (a *App) publishUI() {
	a.syncLiveGit()
	a.initUIRev()
	a.uiRev.Update(func(v *uint64) { *v++ })
}

// sel selects a value of the app's state for a property or a condition. It
// runs again on every publish, and wakes its readers only when the value
// changes.
func sel[T comparable](a *App, fn func() T) *ui.Memo[T] {
	a.initUIRev()
	return a.uiRev.Select(func(*uint64) T { return fn() })
}

// selFunc is sel for values == does not compare, as slices and structs.
func selFunc[T any](a *App, fn func() T, equal func(a, b T) bool) *ui.Memo[T] {
	a.initUIRev()
	return a.uiRev.SelectFunc(func(*uint64) T { return fn() }, equal)
}

// applyThemeIfChanged installs the configured theme only when its inputs
// changed since the last frame.
func (a *App) applyThemeIfChanged() {
	sig := fmt.Sprint(a.cfg.Theme, a.cfg.Sizes, a.fontFamily(fontInterface))
	if sig == a.themeSig {
		return
	}
	a.themeSig = sig
	a.applyTheme()
}

// publishChatRows gives the transcript list its rows when the active
// conversation changed, or an item a row renders did.
func (a *App) publishChatRows() {
	if c := a.active(); c != nil && sameChatItems(a.chat, c.items) {
		if a.chatRowsChat == c.meta.ID && a.chatRowsRev == c.itemsRev {
			return
		}
		a.chatRowsChat, a.chatRowsRev = c.meta.ID, c.itemsRev
	}
	rows, _ := a.activeChatRowsAndKeys()
	a.chatRows.Set(rows)
	// The process window owns a long-lived component per turn so its expand,
	// collapse and live step arrivals animate in place.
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

// uiPublishWhile publishes every frame for as long as cond holds, for a view
// whose state changes outside signals while it shows.
func (a *App) uiPublishWhile(cond func() bool) {
	ui.OnFrame(func(ui.Frame) bool {
		if !cond() {
			return false
		}
		a.publishUI()
		return true
	})
}
