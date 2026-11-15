package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

// chatQuestionDraft is the in-memory answer draft of one AskUserQuestion
// card. Slices are per question index; they are shared by every copy of the
// ChatItem, so the renderer and the submit path see the same selections.
type chatQuestionDraft struct {
	Selected [][]string
	Other    []string
}

func newChatQuestionDraft(questions []ChatQuestion) chatQuestionDraft {
	return chatQuestionDraft{
		Selected: make([][]string, len(questions)),
		Other:    make([]string, len(questions)),
	}
}

// toggle selects or deselects one option. Single-select replaces, a
// multi-select question toggles.
func (d *chatQuestionDraft) toggle(index int, label string, multi bool) {
	if index < 0 || index >= len(d.Selected) {
		return
	}
	if !multi {
		d.Selected[index] = []string{label}
		return
	}
	for i, selected := range d.Selected[index] {
		if selected == label {
			d.Selected[index] = append(d.Selected[index][:i], d.Selected[index][i+1:]...)
			return
		}
	}
	d.Selected[index] = append(d.Selected[index], label)
}

// answer builds one question's answer string. Free text wins for a
// single-select question and is appended for a multi-select one; multiple
// labels are comma-separated, as the tool schema expects.
func (d chatQuestionDraft) answer(index int, q ChatQuestion) string {
	if index < 0 || index >= len(d.Other) {
		return ""
	}
	if text := strings.TrimSpace(d.Other[index]); text != "" {
		if q.MultiSelect && index < len(d.Selected) {
			labels := append(append([]string(nil), d.Selected[index]...), text)
			return strings.Join(labels, ", ")
		}
		return text
	}
	if index < len(d.Selected) && len(d.Selected[index]) > 0 {
		return strings.Join(d.Selected[index], ", ")
	}
	return ""
}

// questionAnswers returns every answer and whether the card is ready to
// submit. Every question needs a non-empty answer: the tool treats a
// missing one as unanswered.
func (item ChatItem) questionAnswers() (map[string]string, bool) {
	if len(item.Questions) == 0 {
		return nil, false
	}
	answers := make(map[string]string, len(item.Questions))
	for i, q := range item.Questions {
		answer := item.QuestionDraft.answer(i, q)
		if strings.TrimSpace(answer) == "" {
			return nil, false
		}
		answers[q.Question] = answer
	}
	return answers, true
}

func (item ChatItem) questionReady() bool {
	_, ok := item.questionAnswers()
	return ok
}

// onQuestionRequest appends one question card per (generation, request id),
// on the same dedupe rules as an approval card. AskUserQuestion never takes
// the generic approval path.
func (a *App) onQuestionRequest(c *chatState, m claude.Message) {
	if c == nil || m.RequestID <= 0 || len(m.Questions) == 0 {
		return
	}
	id := permissionCardID(c.generation, m.RequestID)
	for i := range c.items {
		if c.items[i].ID == id {
			return
		}
	}
	questions := make([]ChatQuestion, 0, len(m.Questions))
	for _, q := range m.Questions {
		options := make([]ChatQuestionOption, 0, len(q.Options))
		for _, option := range q.Options {
			options = append(options, ChatQuestionOption{Label: option.Label, Description: option.Description})
		}
		questions = append(questions, ChatQuestion{
			Header:      q.Header,
			Question:    q.Question,
			MultiSelect: q.MultiSelect,
			Options:     options,
		})
	}
	a.appendChatItem(c, ChatItem{
		ID:              id,
		Kind:            ChatPermission,
		ToolName:        "AskUserQuestion",
		PermissionID:    m.RequestID,
		PermissionState: permissionPending,
		Questions:       questions,
		QuestionDraft:   newChatQuestionDraft(questions),
	})
	// A background chat would otherwise wait unseen. The card stays in that
	// chat; the toast and the system notification only point to it.
	a.notifyChatPrompt(c, "Claude 提问："+questionSummary(questions))
}

// firstPendingQuestion returns the oldest question card still waiting for a
// person. Approval cards are answered through their own shortcut.
func firstPendingQuestion(c *chatState) (ChatItem, bool) {
	if c == nil {
		return ChatItem{}, false
	}
	for _, item := range c.items {
		if item.Kind == ChatPermission && item.PermissionState == permissionPending &&
			len(item.Questions) > 0 {
			return item, true
		}
	}
	return ChatItem{}, false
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
	if !ok || !item.questionReady() {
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
	answers, ok := item.questionAnswers()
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

// questionMessage is the in-chat AskUserQuestion card: a header chip, the
// question, option rows, a free-text field per question, and one submit
// action. It never shows raw JSON or the approval buttons.
func (a *App) questionMessage(c *ui.Context, item ChatItem) {
	t := c.Theme()
	state := item.PermissionState
	if state == "" {
		state = permissionPending
	}
	border := t.Border
	if state == permissionPending {
		border = t.Accent
	}
	chat := a.active()
	ui.Row(c).Children(func() {
		ui.Column(c).Grow(1).MaxWidth(chatContentWidth).Padding(10, 12).Radius(10).
			Background(t.Surface).BorderWidth(0.5).BorderColor(border).Gap(8).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconHelp).FontSize(12).TextColor(t.Accent)
				ui.Text(c, "Claude 提问").FontSize(textSize(textInterface, 0)).TextColor(t.Text).Grow(1).SingleLine()
				ui.Text(c, permissionStateName(state)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			})
			for i, q := range item.Questions {
				if i > 0 {
					hairline(c, t.Border, false)
				}
				a.questionBlock(c, chat, item, i, q, state)
			}
			if item.PermissionError != "" {
				ui.Text(c, item.PermissionError).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine()
			}
			if state != permissionPending {
				return
			}
			ready := item.questionReady()
			if !ready {
				ui.Text(c, "回答全部问题后提交").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			}
			submit := ui.ButtonBase(c.Key("question submit "+item.ID)).KeepFocus().Padding(5, 10).Radius(6).
				Label("question submit").Tooltip("把这些回答发给 Claude")
			submit.Disabled(!ready)
			submit.Children(func() {
				ui.Text(c, "提交").FontSize(textSize(textInterface, 0)).TextColor(t.Accent)
			})
			if submit.Hovered() && ready {
				submit.Background(t.SurfaceHover)
			}
			if ready && submit.Clicked() {
				a.submitQuestionAnswer(chat, item)
			}
		})
	})
}

// questionBlock draws one question. While pending it takes the selections;
// once settled it only shows the chosen answer.
func (a *App) questionBlock(c *ui.Context, chat *chatState, item ChatItem, index int, q ChatQuestion, state string) {
	t := c.Theme()
	ui.Column(c).Gap(5).Children(func() {
		if header := strings.TrimSpace(q.Header); header != "" {
			chip := ui.Row(c).Shrink(0).Padding(2, 6).Radius(4).Background(t.SurfaceHover).
				BorderWidth(0.5).BorderColor(t.Border)
			chip.Children(func() {
				ui.Text(c, header).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			})
		}
		ui.Text(c, q.Question).FontSize(textSize(textBody, 0)).TextColor(t.Text).FillWidth()
		if state != permissionPending {
			if answer := item.QuestionAnswers[q.Question]; answer != "" {
				ui.Text(c, answer).FontSize(textSize(textInterface, 0)).TextColor(t.Text).FillWidth()
			}
			return
		}
		draft := &item.QuestionDraft
		other := ""
		if index < len(draft.Other) {
			other = strings.TrimSpace(draft.Other[index])
		}
		for optionIndex, option := range q.Options {
			selected := false
			if index < len(draft.Selected) {
				for _, label := range draft.Selected[index] {
					if label == option.Label {
						selected = true
						break
					}
				}
			}
			// Free text is the answer for a single-select question, so the
			// options read as unselected while it is present.
			if !q.MultiSelect && other != "" {
				selected = false
			}
			row := ui.ButtonBase(c.Key(fmt.Sprintf("question option %s %d %d", item.ID, index, optionIndex))).
				FillWidth().Justify(ui.Start).Gap(8).Padding(7, 8).Radius(6).
				BorderWidth(0.5).BorderColor(t.Border).
				Label(fmt.Sprintf("question option %s %s", item.ID, option.Label))
			if selected {
				row.BorderColor(t.Accent).Background(raisedSurface(t))
			} else if row.Hovered() {
				row.Background(t.SurfaceHover)
			}
			row.Children(func() {
				questionMark(c, selected, q.MultiSelect, t)
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, option.Label).FontSize(textSize(textInterface, 0)).TextColor(t.Text).FillWidth()
					if option.Description != "" {
						ui.Text(c, option.Description).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).FillWidth()
					}
				})
			})
			if row.Clicked() {
				draft.toggle(index, option.Label, q.MultiSelect)
				if !q.MultiSelect && index < len(draft.Other) {
					draft.Other[index] = ""
				}
				chat.touchItems()
				a.mirrorActive(chat)
			}
		}
		if index < len(draft.Other) {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "其他").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
				input := ui.TextInput(c, &draft.Other[index]).
					Label(fmt.Sprintf("question other %s %d", item.ID, index)).
					Placeholder("输入自定义回答").FontSize(textSize(textInterface, 0)).Grow(1)
				// Window shortcuts must not settle the card under an input
				// method that is still composing the answer.
				if input.Focused() && input.Composing() {
					chat.composer.questionComposing = true
				}
				if input.Changed() {
					chat.touchItems()
					a.mirrorActive(chat)
				}
			})
		}
	})
}

// questionMark is the radio or checkbox at the start of an option row.
func questionMark(c *ui.Context, selected, multi bool, t *ui.Theme) {
	mark := ui.Box(c).Width(14).Height(14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
		BorderWidth(1).BorderColor(t.Border)
	if multi {
		mark.Radius(4)
	} else {
		mark.Radius(7)
	}
	if !selected {
		return
	}
	mark.BorderColor(t.Accent)
	mark.Children(func() {
		if multi {
			ui.Icon(c, iconCheck).FontSize(10).TextColor(t.Accent)
			return
		}
		ui.Icon(c, iconDot).FontSize(7).TextColor(t.Accent)
	})
}
