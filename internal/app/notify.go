package app

import (
	"fmt"

	"github.com/egoist/mygo"
)

// watchNotifications notifies once per (address, turn) when a worker
// enters blocked, error or done (docs/architecture.md 9.3). The first
// snapshot after start or reconnect only seeds the table: existing
// states are not news. Working, idle and heartbeat never notify.
func (a *App) watchNotifications(reset bool) {
	if reset || !a.notifySeeded {
		a.notified = make(map[string]bool, len(a.runs))
		for _, r := range a.runs {
			if key := notifyKey(r); key != "" {
				a.notified[key] = true
			}
		}
		a.notifySeeded = true
		return
	}
	for _, r := range a.runs {
		key := notifyKey(r)
		if key == "" || a.notified[key] {
			continue
		}
		a.notified[key] = true
		a.notifyRun(r)
	}
}

func notifyKey(r Run) string {
	switch r.Status {
	case "blocked", "error", "done":
		return fmt.Sprintf("%s|%d", r.Terminal, r.Turn)
	}
	return ""
}

// notifyRun shows the native notification. It is skipped when the app is
// not packaged (mygo cannot notify without an app bundle) and in tests.
func (a *App) notifyRun(r Run) {
	if a.win == nil || !mygo.NotificationsSupported() {
		return
	}
	body := r.StatusMsg
	if body == "" {
		body = r.Terminal
	}
	_ = mygo.NewNotification(mygo.NotificationOptions{
		ID:    "run:" + r.ID,
		Title: r.Title(),
		Body:  body,
		Group: "jijm",
	}).Show()
}

// RevealRun is the notification click: switch to the run's chat, open its
// card and select it. On a cold start the click arrives before the window;
// it is remembered and applied by AttachWindow. A run the snapshot has not
// delivered yet is remembered until refresh sees it.
func (a *App) RevealRun(id string) {
	if id == "" {
		return
	}
	if a.win == nil {
		a.pendingReveal = id
		return
	}
	a.submit(func() { a.revealRun(id) })
}

// applyPendingReveal retries a remembered notification click. It is a
// no-op when there is none or the run is still missing.
func (a *App) applyPendingReveal() {
	if a.pendingReveal == "" {
		return
	}
	a.revealRun(a.pendingReveal)
}

func (a *App) revealRun(id string) {
	r, ok := a.runByID(id)
	if !ok {
		a.pendingReveal = id
		return
	}
	// The tab cannot move until the chat document names that chat.
	if r.ChatID != "" && a.chatByID(r.ChatID) == nil && !a.chatsLoaded {
		a.pendingReveal = id
		return
	}
	a.pendingReveal = ""
	if r.ChatID != "" && a.chatByID(r.ChatID) != nil {
		a.selectChat(r.ChatID)
	}
	open := a.openCards[id]
	if open == nil {
		open = new(bool)
		a.openCards[id] = open
	}
	*open = true
	a.selectRun(id)
	delete(a.readKeys, id)
	a.readLater(r.Terminal, readLines(r))
	if a.win != nil {
		a.win.Focus()
	}
}
