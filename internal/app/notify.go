package app

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// notificationTimeout bounds osascript, so a blocked system call cannot
// leave a stuck child behind. The UI thread never waits for it.
const notificationTimeout = 5 * time.Second

// notifyTurnEnd tells the person a chat's turn is over. It is skipped
// when the setting is off and when jijm is already in front, and a
// failure is silent: a notification must never affect the conversation.
func (a *App) notifyTurnEnd(c *chatState) {
	if c == nil || !a.cfg.notificationsEnabled() {
		return
	}
	// Headless: no window and no injected notifier means there is no
	// person to tell (tests and embedded use).
	if a.notifier == nil && a.win == nil {
		return
	}
	active := false
	if a.windowActive != nil {
		active = a.windowActive()
	} else if a.win != nil {
		active = mygo.App.IsActive()
	}
	if active {
		return
	}
	body := c.meta.Title
	if body == "" {
		body = "jijm"
	}
	fn := a.notifier
	if fn == nil {
		fn = notifyMacOS
	}
	// Off the UI thread: showing a notification waits on the system.
	go func() { _ = fn("jijm", body) }()
}

// notifyMacOS shows a native notification with osascript. It returns the
// command's error to a caller that supplies its own notifier; production
// ignores it.
func notifyMacOS(title, body string) error {
	ctx, cancel := context.WithTimeout(context.Background(), notificationTimeout)
	defer cancel()
	script := "display notification " + appleScriptLiteral(body) +
		" with title " + appleScriptLiteral(title)
	return exec.CommandContext(ctx, "osascript", "-e", script).Run()
}

// appleScriptLiteral quotes s as an AppleScript string literal, escaping
// the backslash and the quote.
func appleScriptLiteral(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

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
	case "blocked", "error", "done", "lost", "removed":
		// State is part of the key: the same terminal at the same turn
		// going from error to lost is news again, and a lost terminal is
		// exactly the failure a person must not miss.
		return fmt.Sprintf("%s|%d|%s", r.Terminal, r.Turn, r.Status)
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
