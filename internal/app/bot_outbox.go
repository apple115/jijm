package app

import (
	"context"
	"strings"

	"github.com/egoist/mygo"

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
// Under the v1 quiet policy only "waiting for you" and "anomaly" reach the
// Sender; done/progress/info are board-only by construction in the engine.
// Nothing here decides the policy again, so raising proactive_level later needs
// no change in this file.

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
	title, body, ok := botOutboundNotice(msg)
	if !ok {
		return
	}
	a.deliverNotification(mygo.NotificationOptions{
		ID:    notificationID(notificationTarget{Chat: msg.ChatID}),
		Title: title,
		Body:  body,
		Group: "chat:" + msg.ChatID,
	})
}

// botOutboundNotice is the pure class-to-notification mapping. It is not the
// quiet-policy gate: the engine has already admitted the message. An unknown
// class gets no notification rather than a vague one.
func botOutboundNotice(msg bot.Outbound) (title, body string, ok bool) {
	body = strings.TrimSpace(msg.Text)
	if body == "" {
		body = "jijm"
	}
	body = botCapRunes(body, 240)
	switch msg.Class {
	case bot.ClassWaiting:
		title = "Bot 等你决定"
	case bot.ClassAnomaly:
		title = "Bot 异常"
	case bot.ClassDone:
		title = "Bot 完成"
	case bot.ClassProgress:
		title = "Bot 进展"
	case bot.ClassInfo:
		title = "Bot 消息"
	default:
		return "", "", false
	}
	return title, body, true
}
