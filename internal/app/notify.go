package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"jijm/internal/core"
	"jijm/internal/hc"
)

func notificationAttentionStatus(kind string) string {
	switch kind {
	case core.ChatReplyReview:
		return "待验收"
	case core.ChatReplyBlocked:
		return "需要你处理"
	default:
		return ""
	}
}

func notificationLine(s string) string {
	return truncate(strings.Join(strings.Fields(stripANSI(s)), " "), 112)
}

func (a *App) notifyAttention(target notificationTarget, cwd, status, body string) {
	a.notifyAttentionWithContext(nil, target, cwd, status, body)
}

func (a *App) notifyAttentionWithContext(lifetime context.Context, target notificationTarget, cwd, status, body string) {
	project := "未关联项目"
	if p, ok := a.projectByID(target.Project); ok {
		if strings.TrimSpace(p.Name) != "" {
			project = p.Name
		} else if cwd == "" {
			cwd = p.Path
		}
	}
	if project == "未关联项目" && cwd != "" {
		if name := filepath.Base(cwd); name != "." && name != string(filepath.Separator) {
			project = name
		}
	}
	a.deliverNotification(lifetime, mygo.NotificationOptions{
		ID: notificationID(target), Title: truncate(project, 28) + " · " + status,
		Body: notificationLine(body), Group: "project:" + target.Project,
	})
}

func (a *App) deliverNotification(lifetime context.Context, opts mygo.NotificationOptions) {
	if !a.cfg.notificationsEnabled() || a.windowInFront() {
		return
	}
	a.notificationOperationWithContext(notificationSend, opts, lifetime)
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
	a.notifyAttention(notificationTarget{Chat: c.meta.ID, Project: c.meta.ProjectID}, "", "需要你处理", label)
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
// worker reports a live blocker. Snapshots seed the table so a reconnect
// never announces existing blockers again.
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
		if known && old.ID == r.ID && old.Status == r.Status && old.StatusKind == r.StatusKind {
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

func notifyKey(r Run) string {
	if r.Status == "blocked" {
		return fmt.Sprintf("%s|%s|%d|%s", r.ID, r.Terminal, r.Turn, r.StatusKind)
	}
	return ""
}

// notifyRun shares the same permission and delivery path as chat turns. A
// run of an archived chat stays silent: its row is hidden, so an alert would
// point at a conversation the person cannot see in the list.
func (a *App) notifyRun(r Run) {
	c := a.chatByID(r.ChatID)
	if chatArchived(c) {
		return
	}
	if _, pending := firstPendingPermission(c); pending && r.StatusKind == "permission" {
		return
	}
	if _, pending := firstPendingQuestion(c); pending && r.StatusKind == "question" {
		return
	}
	where := r.Title()
	if r.Terminal != "" {
		where += "（" + r.Terminal + "）"
	}
	body := where + " 被阻塞，请查看终端。"
	switch r.StatusKind {
	case "permission":
		body = where + " 等你批准操作，请打开终端。"
	case "question":
		body = where + " 等你回答，请打开终端。"
	case "auth":
		body = where + " 等你登录或授权，请打开终端。"
	default:
		if msg := strings.TrimSpace(r.StatusMsg); msg != "" {
			body += " " + msg
		}
	}
	project := r.Project
	if project == "" && c != nil {
		project = c.meta.ProjectID
	}
	a.notifyAttention(notificationTarget{Run: r.ID, Chat: r.ChatID, Project: project}, r.Cwd, "需要你处理", body)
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
