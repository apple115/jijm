package app

import (
	"context"
	"time"

	"jijm/internal/chatengine"
)

var chatIdleHibernate = time.Hour

var chatIdleSweepEvery = 30 * time.Second

func (a *App) idleLoop(ctx context.Context) {
	ticker := time.NewTicker(chatIdleSweepEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.submit(func() { a.sweepIdleChats(time.Now()) })
		}
	}
}

func (a *App) noteChatActivity(c *chatState) {
	if c != nil {
		c.lastActivity = time.Now()
	}
}

func (a *App) sweepIdleChats(now time.Time) {
	if a == nil || a.stopping {
		return
	}
	for _, c := range a.chats {
		if a.chatIdleDue(c, now) {
			a.hibernateIdleChat(c)
		}
	}
}

func (a *App) chatIdleDue(c *chatState, now time.Time) bool {
	if c == nil || c.orch == nil || c.lastActivity.IsZero() {
		return false
	}
	if c.orchStarting || c.orchWorking || c.orchActing || c.sending || c.flushing {
		return false
	}
	if len(c.pending) != 0 || c.orchQueued != 0 {
		return false
	}
	if ChatRoleOf(c.meta) == ChatRoleBot || chatEngineID(c.meta) != chatengine.Claude {
		return false
	}
	if a.chatIsRemote(c) {
		return false
	}
	if c.agentStatus.tracker.HasActiveKeepAlive(now) {
		return false
	}
	return now.Sub(c.lastActivity) >= chatIdleHibernate
}

func (a *App) hibernateIdleChat(c *chatState) {
	old := a.detachChatUI(c)
	if old != nil {
		go func() { _ = old.Close() }()
	}
}
