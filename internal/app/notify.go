package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo"

	"jijm/internal/claude"
	"jijm/internal/hc"
)

type notificationTurn struct {
	generation int
	active     bool
	resultID   string
}

// Only the live event entry point records turns. Transcript replay never
// passes here. result ends orchWorking before turn_end, so remember it
// separately; duplicate result/turn_end frames must not notify twice.
func (a *App) trackNotificationTurn(c *chatState, m claude.Message) {
	if c == nil {
		return
	}
	if a.notifications.turns == nil {
		a.notifications.turns = make(map[string]notificationTurn)
	}
	turn := a.notifications.turns[c.meta.ID]
	if turn.generation != c.generation {
		turn = notificationTurn{generation: c.generation}
	}
	if m.Type == "event" {
		var msg sdkMessage
		if json.Unmarshal(m.Event, &msg) == nil {
			switch msg.Type {
			case "assistant", "user":
				turn.active = msg.Message != nil
			case "result":
				if msg.UUID != "" && msg.UUID != turn.resultID {
					turn.active = true
					turn.resultID = msg.UUID
				} else if c.orchWorking {
					turn.active = true
				}
			}
		}
	}
	if m.Type == "turn_end" && c.orchWorking {
		turn.active = true
	}
	if m.Type == "error" && m.Scope == "" {
		turn.active = false
	}
	a.notifications.turns[c.meta.ID] = turn
}

func (a *App) clearNotificationTurn(c *chatState) {
	if c == nil || a.notifications.turns == nil {
		return
	}
	turn, ok := a.notifications.turns[c.meta.ID]
	if !ok || !turn.active {
		return
	}
	turn.active = false
	a.notifications.turns[c.meta.ID] = turn
}

func (a *App) notifyTurnEnd(c *chatState, failed bool) {
	if c == nil {
		return
	}
	turn := a.notifications.turns[c.meta.ID]
	if !turn.active {
		return
	}
	turn.active = false
	a.notifications.turns[c.meta.ID] = turn
	if chatArchived(c) {
		// The chat left the visible list, so its turn end is not news. The
		// turn is settled above; unarchiving later must not replay it.
		return
	}
	body := sidebarChatTitle(c.meta.Title)
	if strings.TrimSpace(c.meta.Title) == "" {
		body = "jijm"
	}
	title := "jijm"
	if failed {
		title = "聊天出错"
	}
	a.deliverNotification(mygo.NotificationOptions{
		ID:    notificationID(notificationTarget{Chat: c.meta.ID, Project: c.meta.ProjectID}),
		Title: title, Body: body, Group: "chat:" + c.meta.ID,
	})
}

func (a *App) deliverNotification(opts mygo.NotificationOptions) {
	if !a.cfg.notificationsEnabled() || a.windowInFront() {
		return
	}
	a.notificationOperation(notificationSend, opts)
}

// notifyChatPrompt alerts a person that a chat is waiting for an answer. A
// background chat gets the four-second toast, which names the chat so a
// person with several conversations knows where to look. When jijm is not
// the front app the same prompt becomes a system notification carrying the
// chat's title. The card itself stays in its chat; these only point to it.
func (a *App) notifyChatPrompt(c *chatState, text string) {
	if c == nil || a.stopping || chatArchived(c) {
		return
	}
	label := text
	if strings.TrimSpace(c.meta.Title) != "" {
		label = sidebarChatTitle(c.meta.Title) + "：" + text
	}
	if c.meta.ID != a.activeChatID {
		a.notify(label, false)
	}
	if a.windowInFront() {
		return
	}
	a.deliverNotification(mygo.NotificationOptions{
		ID:    notificationID(notificationTarget{Chat: c.meta.ID, Project: c.meta.ProjectID}),
		Title: "需要你回答", Body: label, Group: "chat:" + c.meta.ID,
	})
}

// windowInFront reports whether jijm is already the active app, in which
// case a notification would only interrupt the person looking at it.
func (a *App) windowInFront() bool {
	if a.windowActive != nil {
		return a.windowActive()
	}
	return a.win != nil && mygo.App.IsActive()
}

// watchNotifications notifies once per (address, turn, status) when a
// worker enters blocked, error, lost or removed (docs/architecture.md 9.3).
// A worker finishing its turn (done) is not news of its own: the chat
// turn_end notification already covers that turn, so done would only be a
// duplicate. The first snapshot after start or reconnect only seeds the
// table: existing states are not news. Working, idle and heartbeat never
// notify. Repeated reports of the same status at the same turn are silent;
// a different status is news again, so lost and the removed that follows it
// each notify once.
func (a *App) watchNotifications(reset bool) {
	seed := reset || !a.notifySeeded
	if seed || a.notified == nil {
		a.notified = make(map[string]bool, len(a.runs))
	}
	previous := a.notifications.runs
	a.notifications.runs = make(map[string]Run, len(a.runs))
	for _, r := range a.runs {
		a.notifications.runs[r.Terminal] = r
		key := notifyKey(r)
		// A watched or bot-owned chat reports its own worker state as a durable
		// inbox event; a status the bot does not care about is ignored there.
		if !seed {
			a.botNotifyRunState(r)
		}
		// A done worker has no key: its turn is already announced by the
		// chat turn_end notification, so it must not alert again here.
		if key == "" || a.notified[key] {
			continue
		}
		old, known := previous[r.Terminal]
		if seed {
			a.notified[key] = true
			continue
		}
		// A turn counter or heartbeat alone is not a status transition;
		// leave its key free for the real transition that may follow.
		if known && old.ID == r.ID && old.Status == r.Status {
			continue
		}
		a.notified[key] = true
		a.notifyRun(r)
	}
	a.notifySeeded = true
}

func (a *App) applyMissedNotifications(m hc.Missed) {
	a.notifySeeded = false // missed is a baseline, not new activity
	a.applySnapshot(hc.Snapshot{Seq: m.Seq, Terminals: m.Terminals})
}

// removed disappears from the reducer's projection. Capture the worker
// before applying that live event, then notify with its click destination.
func (a *App) notifyRemoved(ev hc.Event) {
	if ev.Type != "removed" || !a.notifySeeded {
		return
	}
	for _, r := range a.runs {
		if r.Terminal != ev.Terminal {
			continue
		}
		r.Status = "removed"
		key := notifyKey(r)
		if !a.notified[key] {
			a.notified[key] = true
			a.notifyRun(r)
		}
		return
	}
}

func notifyKey(r Run) string {
	switch r.Status {
	case "blocked", "error", "lost", "removed":
		// State is part of the key: the same terminal at the same turn
		// going from error to lost is news again, and a lost terminal is
		// exactly the failure a person must not miss.
		return fmt.Sprintf("%s|%d|%s", r.Terminal, r.Turn, r.Status)
	}
	return ""
}

// notifyRun shares the same permission and delivery path as chat turns. A
// run of an archived chat stays silent: its row is hidden, so an alert would
// point at a conversation the person cannot see in the list.
func (a *App) notifyRun(r Run) {
	if chatArchived(a.chatByID(r.ChatID)) {
		return
	}
	title, body := runNotification(r)
	a.deliverNotification(mygo.NotificationOptions{
		ID:    notificationID(notificationTarget{Run: r.ID, Chat: r.ChatID, Project: r.Project}),
		Title: title, Body: body, Group: "jijm",
	})
}

// runNotification is the plain-text title and body for a worker. The body
// always names the worker and its address so a person with several
// terminals can tell which one needs attention. blocked says so in words
// at the start, without emoji or colour. Only the states notifyKey accepts
// reach here; a done worker has no wording because it never notifies.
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
	a.applyNotificationTarget()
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
