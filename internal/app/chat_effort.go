package app

import "jijm/internal/claude"

var effortChoices = []string{"", "low", "medium", "high", "xhigh", "max"}

func validEffort(value string) bool {
	for _, choice := range effortChoices {
		if value == choice {
			return true
		}
	}
	return false
}

func effortName(value string) string {
	if value == "" {
		return "继承"
	}
	return value
}

// Effort is session-scoped: no settings files or sidecar restarts are needed.
// The choice is persisted first, then the chat's session applies it. Local
// writes are ordered off the UI thread and only a matching SDK
// acknowledgement clears pending; a remote chat sends chat.set_effort.
func (a *App) setChatEffort(c *chatState, value string) {
	if c == nil || !validEffort(value) {
		return
	}
	c.meta.Effort = value
	c.noteUsed()
	c.effortError = ""
	a.saveChats()
	a.chatSessionFor(c).SetEffort(value)
}

func (a *App) writeChatEffort(c *chatState) {
	if c == nil {
		return
	}
	c.effortPending = false
	c.effortError = ""
	a.syncChatModel(c)
}

func (a *App) onEffort(c *chatState, m claude.Message) {
	if m.RequestID != 0 && m.RequestID != c.effortSeq {
		return
	}
	if m.RequestID == 0 && c.effortPending {
		return
	}
	c.effortKnown, c.effortEffective = m.Known, m.Effective
	if m.RequestID != 0 {
		c.effortPending = false
		c.effortError = ""
	}
}

func effortStatus(c *chatState) (string, string) {
	selected := effortName(c.meta.Effort)
	tip := "推理强度：" + selected
	label := selected
	if c.orch == nil && !c.orchStarting {
		tip += "；下次会话启动时使用"
	} else if c.orchEffort != c.meta.Effort {
		tip += "；当前回合结束后自动应用"
	}
	if c.effortError != "" {
		tip += "；" + c.effortError
	}
	return label, tip
}
