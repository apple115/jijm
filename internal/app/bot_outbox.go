package app

import (
	"context"
	"strings"

	"jijm/internal/bot"
)

// The bot's outbox is delivered by internal/bot: it coalesces messages with the
// same chat and class, applies the rate budget and the proactive level, and
// only calls the Sender for classes that may notify. This file is the app's two
// delivery ends (docs/project-bot.md 3, 6):
//
//   - the Sender appends the text to the bot chat as a normal message and
//     raises a system notification through the existing notifier;
//   - the BoardSink appends the text and refreshes board state without a
//     notification.
//
// The sender can admit messages to the chat separately from the desktop
// banner, which is reserved for a request to the person.

// botOutboxDelivery is the pair of engine callbacks for one App. The function
// fields are the test seam: production fills them with the app methods below,
// while a test can record calls without a UI thread or a live notification
// service.
type botOutboxDelivery struct {
	appendMessage func(bot.Outbound)
	notify        func(bot.Outbound)
	refreshBoard  func()
}

// sender is the engine's notification end. The engine invokes it only for
// messages the quiet policy admits.
func (d botOutboxDelivery) sender() bot.Sender {
	return bot.SenderFunc(func(_ context.Context, msg bot.Outbound) error {
		if d.appendMessage != nil {
			d.appendMessage(msg)
		}
		if d.notify != nil {
			d.notify(msg)
		}
		return nil
	})
}

// boardSink is the engine's board-only end. A board-only message still becomes
// a message in the bot chat; it just does not alert the person.
func (d botOutboxDelivery) boardSink() bot.BoardSink {
	return func(msg bot.Outbound) {
		if d.appendMessage != nil {
			d.appendMessage(msg)
		}
		if d.refreshBoard != nil {
			d.refreshBoard()
		}
	}
}

// botOutboxDelivery wires the engine to this App.
func (a *App) botOutboxDelivery() botOutboxDelivery {
	return botOutboxDelivery{
		appendMessage: a.appendBotOutbound,
		notify:        a.notifyBotOutbound,
		refreshBoard:  a.refreshBotBoard,
	}
}

// appendBotOutbound appends one bot message to its bot chat. The dispatcher
// runs off the UI thread, so the row is written through submit; an unknown
// chat (deleted while the message was queued) is dropped rather than resurrected.
func (a *App) appendBotOutbound(msg bot.Outbound) {
	a.submit(func() {
		c := a.chatByID(msg.ChatID)
		if c == nil {
			return
		}
		a.appendAssistantFor(c, "", msg.Text)
	})
}

// refreshBotBoard re-renders the derived board. The text is already appended;
// this only makes the board reflect it in the current frame.
func (a *App) refreshBotBoard() {
	a.submit(func() { a.refresh() })
}

// notifyBotOutbound raises the system notification for a bot message. It uses
// the same delivery path as every other notification, so permission, the
// foreground check and the click target behave identically.
func (a *App) notifyBotOutbound(msg bot.Outbound) {
	if msg.Class != bot.ClassWaiting || strings.TrimSpace(msg.Text) == "" {
		return
	}
	// The bot sender is asynchronous. Resolve the project and window on the UI thread.
	a.submit(func() {
		c := a.chatByID(msg.ChatID)
		if c != nil && !chatArchived(c) {
			a.notifyAttention(notificationTarget{Chat: c.meta.ID, Project: c.meta.ProjectID}, "", "需要你处理", msg.Text)
		}
	})
}
