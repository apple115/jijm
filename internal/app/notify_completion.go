package app

import (
	"context"
	"fmt"
	"strings"

	"jijm/internal/bark"
	"jijm/internal/core"
)

// botChatTurnID names one completed chat turn. The SDK result uuid is stable
// across the result and turn_end frames, so a repeated turn_end dedupes. A
// turn without a result falls back to the sidecar generation and the row
// count, which still changes between two different turns.
func (a *App) botChatTurnID(c *chatState) string {
	if c == nil {
		return ""
	}
	if turn, ok := a.notifications.turns[c.meta.ID]; ok {
		if id := strings.TrimSpace(turn.resultID); id != "" {
			return id
		}
	}
	return fmt.Sprintf("g%d#%d", c.generation, c.seq)
}

func (a *App) planTurnCompletion(c *chatState, failed bool, errText string) (bark.Config, bark.Message, bool) {
	if c == nil || a.stopping || chatArchived(c) {
		return bark.Config{}, bark.Message{}, false
	}
	if core.ChatRoleOf(c.meta) == core.ChatRoleBot {
		return bark.Config{}, bark.Message{}, false
	}
	if a.chatIsRemote(c) {
		return bark.Config{}, bark.Message{}, false
	}
	cfg := bark.Config{}
	if a.cfg.Bark != nil {
		cfg = *a.cfg.Bark
	}
	if !cfg.Configured() || !cfg.CompletionEnabled() {
		return bark.Config{}, bark.Message{}, false
	}
	if len(c.pending) > 0 || c.orchQueued > 0 {
		return bark.Config{}, bark.Message{}, false
	}
	if _, pending := firstPendingPermission(c); pending {
		return bark.Config{}, bark.Message{}, false
	}
	if _, pending := firstPendingQuestion(c); pending {
		return bark.Config{}, bark.Message{}, false
	}
	if a.windowInFront() && c.meta.ID == a.activeChatID {
		return bark.Config{}, bark.Message{}, false
	}
	turnID := a.botChatTurnID(c)
	if turnID == "" {
		return bark.Config{}, bark.Message{}, false
	}
	if a.notifications.completed == nil {
		a.notifications.completed = make(map[string]string)
	}
	if a.notifications.completed[c.meta.ID] == turnID {
		return bark.Config{}, bark.Message{}, false
	}
	a.notifications.completed[c.meta.ID] = turnID

	title := strings.TrimSpace(c.meta.Title)
	if title == "" {
		title = "jijm"
	}
	body := "已完成"
	if failed {
		body = "运行失败"
		if msg := strings.TrimSpace(errText); msg != "" {
			body += "：" + notificationLine(msg)
		}
	} else if text := core.LastAssistantText(c.items); text != "" {
		body = notificationLine(text)
	}
	return cfg, bark.Message{
		Title: title,
		Body:  body,
		URL:   "jijm://chat/" + c.meta.ID,
		Group: "jijm",
	}, true
}

func (a *App) notifyTurnCompleted(c *chatState, failed bool, errText string) {
	cfg, msg, ok := a.planTurnCompletion(c, failed, errText)
	if !ok {
		return
	}
	go func() {
		_ = (bark.Sender{}).Send(context.Background(), cfg, msg)
	}()
}
