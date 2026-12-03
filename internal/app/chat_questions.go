package app

import (
	"context"
	"strings"
)

// firstPendingQuestion returns the oldest question card still waiting for a
// person. Approval cards are answered through their own shortcut.
func firstPendingQuestion(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	f := c.itemFacts()
	return f.pendingQuestion, f.hasPendingQuestion
}

// submitPendingQuestion submits exactly one card, the oldest question in the
// active chat. It does nothing while an input method is composing into a
// question's free-text field or until every question has an answer.
func (a *App) submitPendingQuestion() {
	c := a.active()
	if c == nil || c.composer.questionComposing {
		return
	}
	item, ok := firstPendingQuestion(c)
	if !ok || !item.QuestionsReady() {
		return
	}
	a.submitQuestionAnswer(c, item)
}

// questionSummary names the card in a notification: the first header when
// present, else the first question.
func questionSummary(questions []ChatQuestion) string {
	if len(questions) == 0 {
		return "回答"
	}
	q := questions[0]
	if header := strings.TrimSpace(q.Header); header != "" {
		return header
	}
	return truncate(strings.TrimSpace(q.Question), 60)
}

// submitQuestionAnswer sends the card's answers once. The card settles
// immediately; a failed write puts it back to pending so the person can try
// again, exactly like an approval decision.
func (a *App) submitQuestionAnswer(c *chatState, item ChatItem) {
	if c == nil || item.Kind != ChatPermission || item.PermissionState != permissionPending ||
		len(item.Questions) == 0 {
		return
	}
	answers, ok := item.CollectedAnswers()
	if !ok {
		return
	}
	// The answer settled the prompt: the next keystroke belongs in the
	// composer, where the person continues with Claude.
	c.composer.restoreFocus = true
	if a.chatIsRemote(c) {
		a.answerRemoteQuestion(c, item, answers)
		return
	}
	session, ok := c.orch.(interface {
		AnswerQuestion(int, map[string]string) error
	})
	if !ok {
		a.appendNoticeFor(c, "当前 sidecar 不支持回答提问", true)
		return
	}
	a.answerQuestionCard(c, item, session, answers)
}

// answerQuestionCard settles one card with explicit answers, the same
// optimistic path a desktop submit takes. The caller owns validation. A
// failed write restores pending and leaves the existing failure notice.
func (a *App) answerQuestionCard(c *chatState, item ChatItem, session interface {
	AnswerQuestion(int, map[string]string) error
}, answers map[string]string) {
	a.clearChatUnread(c.meta.ID)
	gen := c.generation
	a.setQuestionCardStateByID(c, item.ID, permissionAnswered, answers, "")
	go func() {
		err := session.AnswerQuestion(item.PermissionID, answers)
		if err == nil {
			return
		}
		a.submit(func() {
			if c.generation != gen {
				return
			}
			// An expiry may have settled the card while the write was in
			// flight. Only a card still showing our optimistic answer is
			// answerable again.
			if current, ok := a.permissionCardState(c, item.ID); !ok || current != permissionAnswered {
				return
			}
			a.setQuestionCardStateByID(c, item.ID, permissionPending, nil, err.Error())
			a.appendNoticeFor(c, "发送回答失败："+err.Error(), true)
		})
	}()
}

// answerRemoteQuestion sends one card's answers over the chat's live link.
// The card settles immediately; a failed write restores pending and leaves
// a notice, so an unreachable host never hides an answer it never received.
func (a *App) answerRemoteQuestion(c *chatState, item ChatItem, answers map[string]string) {
	link := a.remoteChatLink()
	if link == nil || link.ChatID() != c.meta.ID || link.State() != remoteChatOnline {
		a.appendRemoteNotice(c, "host 未连接，无法发送回答", true)
		return
	}
	gen := c.generation
	a.clearChatUnread(c.meta.ID)
	a.setQuestionCardStateByIDLocal(c, item.ID, permissionAnswered, answers, "")
	params := map[string]any{
		"chat_id":       c.meta.ID,
		"permission_id": item.PermissionID,
		"answers":       answers,
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
		defer cancel()
		err := link.Call(ctx, "chat.answer_question", params, nil)
		if err == nil {
			return
		}
		a.submit(func() {
			if c.generation != gen {
				return
			}
			if current, ok := a.permissionCardState(c, item.ID); !ok || current != permissionAnswered {
				return
			}
			a.setQuestionCardStateByIDLocal(c, item.ID, permissionPending, nil, err.Error())
			a.appendRemoteNotice(c, "发送回答失败："+err.Error(), true)
		})
	}()
}

// questionAnswersFor validates answers supplied from outside the desktop
// draft, keyed by question text, and returns them trimmed. Every question
// must be answered and no unknown key may appear.
func questionAnswersFor(questions []ChatQuestion, answers map[string]string) (map[string]string, bool) {
	if len(questions) == 0 || len(answers) == 0 {
		return nil, false
	}
	out := make(map[string]string, len(questions))
	for _, question := range questions {
		answer := strings.TrimSpace(answers[question.Question])
		if answer == "" {
			return nil, false
		}
		out[question.Question] = answer
	}
	if len(out) != len(answers) {
		return nil, false
	}
	return out, true
}

// setQuestionCardStateByID settles one question card in place. A nil answers
// keeps the previous contents, so a failed write restores pending without
// losing what the person chose.
func (a *App) setQuestionCardStateByID(c *chatState, id, state string, answers map[string]string, errText string) {
	a.setQuestionCardStateInPlace(c, id, state, answers, errText, true)
}

// setQuestionCardStateByIDLocal settles a card without writing the chat
// document: a remote chat's document belongs to its host.
func (a *App) setQuestionCardStateByIDLocal(c *chatState, id, state string, answers map[string]string, errText string) {
	a.setQuestionCardStateInPlace(c, id, state, answers, errText, false)
}

func (a *App) setQuestionCardStateInPlace(c *chatState, id, state string, answers map[string]string, errText string, persist bool) {
	if c == nil {
		return
	}
	for i := range c.items {
		if c.items[i].ID != id || c.items[i].Kind != ChatPermission || len(c.items[i].Questions) == 0 {
			continue
		}
		c.items[i].PermissionState = state
		if state != permissionPending {
			a.dismissNotificationPrompt(c, c.items[i])
		}
		fields := map[string]any{
			"permission_state": state,
			"permission_error": errText,
		}
		if answers != nil {
			c.items[i].QuestionAnswers = answers
			fields["question_answers"] = answers
		}
		c.items[i].PermissionError = errText
		if persist {
			a.persistChatFields(c, c.items[i], fields)
		}
		c.touchItems()
		a.mirrorActive(c)
		return
	}
}
