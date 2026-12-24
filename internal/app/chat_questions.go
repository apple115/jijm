package app

import (
	"context"
	"strings"
)

func firstPendingQuestion(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	f := c.itemFacts()
	return f.pendingQuestion, f.hasPendingQuestion
}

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

func (a *App) submitQuestionAnswer(c *chatState, item ChatItem) {
	if c == nil || item.Kind != ChatPermission || item.PermissionState != permissionPending ||
		len(item.Questions) == 0 {
		return
	}
	answers, ok := item.CollectedAnswers()
	if !ok {
		return
	}

	c.composer.restoreFocus = true
	a.answerRemoteQuestion(c, item, answers)
}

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

func (a *App) setQuestionCardStateByID(c *chatState, id, state string, answers map[string]string, errText string) {
	a.setQuestionCardStateInPlace(c, id, state, answers, errText, true)
}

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
