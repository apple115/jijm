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
	if a.windowInFront() {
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

// windowInFront reports whether jijm is already the active app, in which
// case a notification would only interrupt the person looking at it.
func (a *App) windowInFront() bool {
	if a.windowActive != nil {
		return a.windowActive()
	}
	return a.win != nil && mygo.App.IsActive()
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

// watchNotifications notifies once per (address, turn, status) when a
// worker enters blocked, error, done, lost or removed
// (docs/architecture.md 9.3). The first snapshot after start or reconnect
// only seeds the table: existing states are not news. Working, idle and
// heartbeat never notify. Repeated reports of the same status at the same
// turn are silent; a different status is news again, so lost and the
// removed that follows it each notify once.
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

// notifyRun shows the native notification for a worker's terminal state.
// It obeys the same completion-notification switch as notifyTurnEnd and is
// silent while jijm is in front. The injected notifier is the test seam;
// production uses mygo so a click keeps its run id.
func (a *App) notifyRun(r Run) {
	if !a.cfg.notificationsEnabled() {
		return
	}
	if a.windowInFront() {
		return
	}
	title, body := runNotification(r)
	if fn := a.notifier; fn != nil {
		_ = fn(title, body)
		return
	}
	// Not packaged: mygo cannot notify without an app bundle, and there is
	// no window to click back to.
	if a.win == nil || !mygo.NotificationsSupported() {
		return
	}
	_ = mygo.NewNotification(mygo.NotificationOptions{
		ID:    "run:" + r.ID,
		Title: title,
		Body:  body,
		Group: "jijm",
	}).Show()
}

// runNotification is the plain-text title and body for a worker. The body
// always names the worker and its address so a person with several
// terminals can tell which one needs attention. blocked says so in words
// at the start, without emoji or colour.
func runNotification(r Run) (title, body string) {
	name := r.Title()
	where := name
	if r.Terminal != "" {
		where = name + "（" + r.Terminal + "）"
	}
	switch r.Status {
	case "blocked":
		title = "需要你处理：" + name
		body = "【需要你处理】worker " + where + " 被阻塞"
	case "error":
		title = "worker 出错：" + name
		body = "worker " + where + " 出错"
	case "done":
		title = "worker 完成：" + name
		body = "worker " + where + " 已完成"
	case "lost":
		title = "worker 断开：" + name
		body = "worker " + where + " 已断开（lost），可能仍在运行"
	case "removed":
		title = "worker 已移除：" + name
		body = "worker " + where + " 已移除（removed）"
	default:
		title = name
		body = "worker " + where
	}
	if msg := strings.TrimSpace(r.StatusMsg); msg != "" {
		body += "：" + msg
	}
	return title, body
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
