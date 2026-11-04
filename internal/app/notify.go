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

// RevealRun is the notification click: focus the run and open its card.
func (a *App) RevealRun(id string) {
	if a.win == nil {
		return
	}
	a.submit(func() {
		if open := a.openCards[id]; open != nil {
			*open = true
		}
		a.selectRun(id)
		if r, ok := a.runByID(id); ok {
			delete(a.readKeys, id)
			a.readLater(r.Terminal, readLines(r))
		}
		if a.win != nil {
			a.win.Focus()
		}
	})
}
