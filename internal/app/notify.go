package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"jijm/internal/core"
	"jijm/internal/hc"
	"jijm/internal/i18n"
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
	a.deliverNotification(nil, a.attentionNotification(target, cwd, status, body))
}

func (a *App) attentionNotification(target notificationTarget, cwd, status, body string) mygo.NotificationOptions {
	project := ""
	if p, ok := a.projectByID(target.Project); ok {
		if strings.TrimSpace(p.Name) != "" {
			project = p.Name
		} else if cwd == "" {
			cwd = p.Path
		}
	}
	if project == "" && cwd != "" {
		if name := filepath.Base(cwd); name != "." && name != string(filepath.Separator) {
			project = name
		}
	}
	if project == "" {
		project = i18n.T("No project", "未关联项目")
	}
	return mygo.NotificationOptions{
		ID: notificationID(target), Title: truncate(project, 28) + " · " + status,
		Body: notificationLine(body), Group: "project:" + target.Project,
	}
}

func (a *App) deliverNotification(lifetime context.Context, opts mygo.NotificationOptions) {
	if !a.cfg.notificationsEnabled() || a.windowInFront() {
		return
	}
	a.notificationOperationWithContext(notificationSend, opts, lifetime)
}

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

func (a *App) windowInFront() bool {
	if a.windowActive != nil {
		return a.windowActive()
	}
	return a.win != nil && mygo.App.IsActive()
}

func (a *App) focusWindow() {
	if a.winDestroyed {
		a.submit(a.recreateWindow)
		return
	}
	if a.win == nil {
		return
	}
	a.submit(func() {
		if a.win != nil {
			a.win.Focus()
		}
	})
}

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

		if known && old.ID == r.ID && old.Status == r.Status && old.StatusKind == r.StatusKind {
			continue
		}
		a.notified[key] = true
		a.notifyRun(r)
	}
	a.notifySeeded = true
}

func (a *App) applyMissedNotifications(m hc.Missed) {
	a.notifySeeded = false
	a.applySnapshot(hc.Snapshot{Seq: m.Seq, Terminals: m.Terminals})
}

func notifyKey(r Run) string {
	if r.Status == "blocked" {
		return fmt.Sprintf("%s|%s|%d|%s", r.ID, r.Terminal, r.Turn, r.StatusKind)
	}
	return ""
}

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
	a.focusWindow()
}
