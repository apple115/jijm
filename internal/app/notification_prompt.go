package app

import (
	"context"
	"encoding/json"
	"strings"

	"jijm/internal/platform"
)

type notificationPromptKey struct {
	chat string
	item string
}

type notificationPrompt struct {
	target     notificationTarget
	generation int
	cancel     context.CancelFunc
}

func (a *App) notifyPromptCard(c *chatState, item ChatItem, command string) {
	if c == nil || a.stopping || chatArchived(c) || item.Kind != ChatPermission || item.PermissionState != permissionPending {
		return
	}
	if !a.cfg.notificationsEnabled() || a.windowInFront() || a.notificationService() == nil {
		return
	}
	key := notificationPromptKey{chat: c.meta.ID, item: liveRowKey(item)}
	if _, exists := a.notifications.prompts[key]; exists || key.item == "" {
		return
	}
	target := notificationTarget{Chat: c.meta.ID, Project: c.meta.ProjectID, Item: key.item}
	body := "请查看「" + sidebarChatTitle(c.meta.Title) + "」中的权限请求。"
	if isQuestionPrompt(item) {
		body = "请回答「" + sidebarChatTitle(c.meta.Title) + "」中的问题。"
		if len(item.Questions) > 0 {
			body += questionSummary(item.Questions)
		}
	} else if command != "" && !a.chatIsRemote(c) {
		target.Approval = newRunID()
		body = "请求在项目中运行 " + command + "。请选择允许一次或拒绝。"
	} else if label := notificationToolLabel(item.ToolName); label != "" {
		body = "请查看权限请求。" + label + "。"
	}
	lifetime, cancel := context.WithCancel(context.Background())
	if a.notifications.prompts == nil {
		a.notifications.prompts = make(map[notificationPromptKey]notificationPrompt)
	}
	a.notifications.prompts[key] = notificationPrompt{target: target, generation: c.generation, cancel: cancel}
	a.notifyAttentionWithContext(lifetime, target, "", "需要你处理", body)
}

// Only commands whose complete input can be shown on a banner get buttons.
// Use the original input, since the card's projected detail can omit fields.
func notificationApprovalCommand(tool string, input json.RawMessage, blockedPath string) string {
	if (tool != "Bash" && tool != "run_command") || blockedPath != "" {
		return ""
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(input, &args) != nil {
		return ""
	}
	for key := range args {
		if key != "command" && key != "description" {
			return ""
		}
	}
	var command string
	if json.Unmarshal(args["command"], &command) != nil {
		return ""
	}
	switch command {
	case "git status", "git status --short", "git diff --stat", "go test ./internal/app", "go test ./...":
		return command
	default:
		return ""
	}
}

func notificationToolLabel(tool string) string {
	switch tool {
	case "Bash", "run_command":
		return "请求运行命令"
	case "Read", "read_file":
		return "请求读取文件"
	case "Write", "Edit", "NotebookEdit", "write_file", "edit_file":
		return "请求修改文件"
	case "WebFetch":
		return "请求访问网页"
	default:
		return ""
	}
}

func (a *App) dismissNotificationPrompt(c *chatState, item ChatItem) {
	key := notificationPromptKey{chat: c.meta.ID, item: liveRowKey(item)}
	prompt, ok := a.notifications.prompts[key]
	if !ok {
		return
	}
	delete(a.notifications.prompts, key)
	prompt.cancel()
	if service, ok := a.notificationService().(nativeNotificationService); ok {
		service.remove(notificationID(prompt.target))
	}
}

// HandleNotificationAction runs on the UI thread. Tokens are only valid in the
// process and sidecar generation that issued them. A cold click can still
// open the original card, including cards restored from the document.
func (a *App) HandleNotificationAction(id, action string) {
	if action != platform.NotificationAllowOnce && action != platform.NotificationDeny {
		return
	}
	target, ok := parseNotificationTarget(id)
	if !ok || target.Approval == "" {
		return
	}
	if a.win == nil && a.post == nil {
		a.RevealNotification(id)
		return
	}
	a.submit(func() {
		if a.applyNotificationApproval(target, action == platform.NotificationAllowOnce) {
			return
		}
		a.notifications.pending = &target
		a.applyNotificationTarget()
	})
}

func (a *App) applyNotificationApproval(target notificationTarget, allow bool) bool {
	key := notificationPromptKey{chat: target.Chat, item: target.Item}
	prompt, ok := a.notifications.prompts[key]
	c := a.chatByID(target.Chat)
	if !ok || prompt.target != target || c == nil || a.stopping || !a.cfg.notificationsEnabled() ||
		c.generation != prompt.generation || c.orchClosed || c.meta.ProjectID != target.Project ||
		chatArchived(c) || a.chatIsRemote(c) {
		return false
	}
	if _, ok := c.orch.(interface{ DecidePermission(int, bool) error }); !ok {
		return false
	}
	for _, item := range c.items {
		if liveRowKey(item) == key.item && item.Kind == ChatPermission && item.PermissionState == permissionPending &&
			!isQuestionPrompt(item) && item.ID == permissionCardID(c.generation, item.PermissionID) {
			a.decidePermission(c, item, allow)
			return true
		}
	}
	return false
}

func isQuestionPrompt(item ChatItem) bool {
	return len(item.Questions) > 0 || strings.EqualFold(item.ToolName, "AskUserQuestion")
}
