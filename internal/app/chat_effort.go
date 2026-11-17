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
	session, ok := c.orch.(interface{ SetEffort(string, int) error })
	if !ok {
		c.effortError = "当前 sidecar 不支持运行时推理强度设置"
		return
	}
	c.effortSeq++
	seq, gen, value := c.effortSeq, c.generation, c.meta.Effort
	c.effortPending = true
	previous := c.effortWriteDone
	done := make(chan struct{})
	c.effortWriteDone = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		err := session.SetEffort(value, seq)
		if err != nil {
			a.submit(func() {
				if c.generation != gen || c.effortSeq != seq {
					return
				}
				c.effortPending = false
				c.effortError = err.Error()
				a.notify("设置推理强度失败："+err.Error(), true)
			})
		}
	}()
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
	} else if c.effortKnown {
		actual := "未发送"
		if c.effortEffective != nil {
			actual = *c.effortEffective
		}
		label = actual
		tip += "；SDK 当前值：" + actual
	} else {
		// The SDK has not reported the effective level yet. Keep the chosen
		// value on the chip: a bare "?" reads as help or an error, and the
		// tooltip already says the live value is unknown.
		tip += "；实际值未报告"
	}
	if c.effortPending {
		tip += "；等待 SDK 确认（不打断当前回合）"
	}
	if c.effortError != "" {
		tip += "；" + c.effortError
	}
	return label, tip
}
