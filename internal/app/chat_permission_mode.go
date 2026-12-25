package app

import (
	"context"
	"strconv"
	"strings"

	"jijm/internal/claude"
)

var permissionModeChoices = []string{"auto", "bypassPermissions"}

const (
	permissionAllowed  = "allowed"
	permissionDenied   = "denied"
	permissionAnswered = "answered"
)

func validPermissionMode(value string) bool {
	for _, choice := range permissionModeChoices {
		if value == choice {
			return true
		}
	}
	return false
}

func permissionModeForChat(c Chat) string {
	return claude.NormalizePermissionMode(c.Mode)
}

func permissionModeName(value string) string {
	switch value {
	case "bypassPermissions":
		return "Bypass permissions"
	default:
		return "Auto"
	}
}

func permissionModeLabels() []string {
	labels := make([]string, 0, len(permissionModeChoices))
	for _, choice := range permissionModeChoices {
		labels = append(labels, permissionModeName(choice))
	}
	return labels
}

func permissionModeValue(label string) (string, bool) {
	for _, choice := range permissionModeChoices {
		if permissionModeName(choice) == label {
			return choice, true
		}
	}
	return "", false
}

func permissionModeDescription(value string) string {
	switch value {
	case "bypassPermissions":
		return "skip every permission check (trusted environments only)"
	default:
		return "classify and allow safe operations automatically (default)"
	}
}

func (a *App) permissionModeStatus(c *chatState) (string, string) {
	mode := permissionModeForChat(c.meta)
	label := permissionModeName(mode)
	var meanings []string
	for _, choice := range permissionModeChoices {
		meanings = append(meanings, permissionModeName(choice)+" = "+permissionModeDescription(choice))
	}
	tip := "Permission mode: " + label + ". " + strings.Join(meanings, "; ")
	if a.remoteChatWorking(c) {
		tip += "; applied after the current turn"
	}
	if c.modeError != "" {
		tip += "；" + c.modeError
	}
	return label, tip
}

func (a *App) setChatPermissionMode(c *chatState, value string) {
	if c == nil || !validPermissionMode(value) {
		return
	}
	c.meta.Mode = value
	c.noteUsed()
	c.modeError = ""
	a.saveChats()
	a.chatSessionFor(c).SetPermission(value)
}

func (a *App) writeRemoteChatPermissionMode(c *chatState, value string) {
	if c == nil || !validPermissionMode(value) {
		return
	}
	c.modeTarget = value
	c.modePending = true
	c.modeError = ""
	a.mirrorActive(c)
	a.sendRemoteChatPermissionMode(c)
}

func (a *App) sendRemoteChatPermissionMode(c *chatState) {
	if c == nil || !c.modePending {
		return
	}
	mode := c.modeTarget
	if !validPermissionMode(mode) {
		mode = permissionModeForChat(c.meta)
	}
	if c.modeAck == mode {
		c.modePending = false
		a.mirrorActive(c)
		return
	}
	if c.modeRemoteInFlight {
		return
	}
	link := a.remoteChatLinkForHost(c.meta.HostID)
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline {
		return
	}
	c.modeRemoteSeq++
	seq := c.modeRemoteSeq
	c.modeRemoteInFlight = true
	chatID, gen := c.meta.ID, c.generation
	projectID, title := c.meta.ProjectID, c.meta.Title
	createSettings := newChatSettings(c.meta)
	createSettings.Mode = &mode
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		settings, settledID, err := a.callChatSetting(ctx, link, "chat.set_permission", chatID, projectID, title, mode, createSettings)
		chatID = settledID
		a.submit(func() {
			if seq != c.modeRemoteSeq {

				return
			}
			c.modeRemoteInFlight = false
			if c.meta.ID != chatID || c.generation != gen || c.modeTarget != mode {

				if c.modePending {
					a.sendRemoteChatPermissionMode(c)
				}
				return
			}
			if err != nil {
				c.modeError = err.Error()
				a.notify("设置权限模式失败："+err.Error(), true)
				a.mirrorActive(c)
				return
			}
			if settings.Mode != mode || settings.ModeError != "" {

				c.modeError = settings.ModeError
				if c.modeError != "" {
					a.notify("设置权限模式失败："+c.modeError, true)
				}
				a.mirrorActive(c)
				return
			}
			c.modeAck = mode
			c.modePending = false
			a.mirrorActive(c)
		})
	}()
}

func (a *App) flushRemoteChatPermissionModes() {
	for _, c := range a.chats {
		if c == nil || !c.modePending {
			continue
		}
		a.sendRemoteChatPermissionMode(c)
	}
}

func permissionInputSummary(detail string) string {
	return truncate(strings.Join(strings.Fields(detail), " "), 120)
}

func firstPendingPrompt(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	f := c.itemFacts()
	return f.pending, f.hasPending
}

func firstPendingPermission(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	f := c.itemFacts()
	return f.pendingPermission, f.hasPendingPermission
}

func (a *App) answerPendingPermission(allow bool) {
	c := a.active()
	if c == nil || c.composer.questionComposing {
		return
	}
	item, ok := firstPendingPermission(c)
	if !ok {
		return
	}
	a.decidePermission(c, item, allow)
}

func permissionCardID(generation, requestID int) string {
	return "permission:" + strconv.Itoa(generation) + ":" + strconv.Itoa(requestID)
}

func (a *App) setPermissionCardStateByIDLocal(c *chatState, id, state, errText string) {
	a.setPermissionCardStateInPlace(c, id, state, errText, false)
}

func (a *App) setPermissionCardStateInPlace(c *chatState, id, state, errText string, persist bool) {
	for i := range c.items {
		if c.items[i].ID != id || c.items[i].Kind != ChatPermission {
			continue
		}
		c.items[i].PermissionState = state
		c.items[i].PermissionError = errText
		if state != permissionPending {
			a.dismissNotificationPrompt(c, c.items[i])
		}
		if persist {
			a.persistChatFields(c, c.items[i], map[string]any{
				"permission_state": state,
				"permission_error": errText,
			})
		}
		c.touchItems()
		a.mirrorActive(c)
		return
	}
}

func (a *App) permissionCardState(c *chatState, id string) (string, bool) {
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatPermission {
			return c.items[i].PermissionState, true
		}
	}
	return "", false
}

func (a *App) expirePermissionCardsFor(c *chatState) {
	if c == nil {
		return
	}
	changed := false
	for i := range c.items {
		if c.items[i].Kind == ChatPermission && c.items[i].PermissionState == permissionPending {
			c.items[i].PermissionState = permissionExpired
			a.dismissNotificationPrompt(c, c.items[i])
			a.persistChatFields(c, c.items[i], map[string]any{
				"permission_state": permissionExpired,
			})
			changed = true
		}
	}
	if changed {
		c.touchItems()
		a.mirrorActive(c)
	}
}

func (a *App) decidePermission(c *chatState, item ChatItem, allow bool) {
	if c == nil || item.Kind != ChatPermission || item.PermissionState != permissionPending {
		return
	}
	a.clearChatUnread(c.meta.ID)
	a.decideRemotePermission(c, item, allow)
}

func (a *App) decideRemotePermission(c *chatState, item ChatItem, allow bool) {
	link := a.remoteChatLink()
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline {
		a.appendRemoteNotice(c, "host 未连接，无法发送权限决定", true)
		return
	}
	state := permissionDenied
	if allow {
		state = permissionAllowed
	}
	a.setPermissionCardStateByIDLocal(c, item.ID, state, "")
	c.composer.restoreFocus = true
	gen := c.generation
	params := map[string]any{
		"chat_id":       c.meta.ID,
		"permission_id": item.PermissionID,
		"allow":         allow,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		err := link.Call(ctx, "approval.resolve", params, nil)
		if err == nil {
			return
		}
		a.submit(func() {
			if c.generation != gen {
				return
			}
			if current, ok := a.permissionCardState(c, item.ID); !ok || current != state {
				return
			}
			a.setPermissionCardStateByIDLocal(c, item.ID, permissionPending, err.Error())
			a.appendRemoteNotice(c, "发送权限决定失败："+err.Error(), true)
		})
	}()
}

func permissionStateName(state string) string {
	switch state {
	case permissionAllowed:
		return "已允许"
	case permissionDenied:
		return "已拒绝"
	case permissionExpired:
		return "已失效"
	case permissionAnswered:
		return "已回答"
	default:
		return "等待回答"
	}
}
