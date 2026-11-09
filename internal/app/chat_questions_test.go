package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

type questionAnswerCall struct {
	requestID int
	answers   map[string]string
}

type questionSession struct {
	fakeOrch
	answers chan questionAnswerCall
	err     error
}

func (s *questionSession) AnswerQuestion(requestID int, answers map[string]string) error {
	if s.answers != nil {
		copied := make(map[string]string, len(answers))
		for question, answer := range answers {
			copied[question] = answer
		}
		s.answers <- questionAnswerCall{requestID, copied}
	}
	return s.err
}

func waitQuestionAnswer(t *testing.T, calls <-chan questionAnswerCall) questionAnswerCall {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(5 * time.Second):
		t.Fatal("question answer write missing")
		return questionAnswerCall{}
	}
}

func testQuestion(request string, multi bool) claude.Question {
	return claude.Question{
		Header:      "Test",
		Question:    request,
		MultiSelect: multi,
		Options: []claude.QuestionOption{
			{Label: "A", Description: "Choose option A"},
			{Label: "B", Description: "Choose option B"},
		},
	}
}

func TestQuestionRequestAppendsAQuestionCardNotAnApproval(t *testing.T) {
	a := New("")
	c := a.active()
	a.onClaudeFor(c, claude.Message{
		Type: "question_request", RequestID: 4, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	if len(c.items) != 1 {
		t.Fatalf("items %+v", c.items)
	}
	card := c.items[0]
	if card.Kind != ChatPermission || card.PermissionID != 4 || card.PermissionState != permissionPending {
		t.Fatalf("card %+v", card)
	}
	if len(card.Questions) != 1 || card.Questions[0].Question != "Pick one?" ||
		card.Questions[0].Header != "Test" || len(card.Questions[0].Options) != 2 {
		t.Fatalf("questions %+v", card.Questions)
	}
	// The card never falls back to the approval summary or raw input.
	if card.ToolDetail != "" || card.PermissionNote != "" {
		t.Fatalf("generic approval fields on a question card: %+v", card)
	}
	if len(card.QuestionDraft.Selected) != 1 || len(card.QuestionDraft.Other) != 1 {
		t.Fatalf("draft %+v", card.QuestionDraft)
	}

	a.onClaudeFor(c, claude.Message{
		Type: "question_request", RequestID: 4, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	if len(c.items) != 1 {
		t.Fatal("duplicate question request appended another card")
	}
	a.onClaudeFor(c, claude.Message{Type: "question_request", RequestID: 5, ToolName: "AskUserQuestion"})
	if len(c.items) != 1 {
		t.Fatal("a question request without questions appended a card")
	}
}

func TestQuestionAnswerDraftHandlesSingleMultiAndFreeText(t *testing.T) {
	questions := []ChatQuestion{
		{Header: "One", Question: "Pick one?", Options: []ChatQuestionOption{{Label: "A"}, {Label: "B"}}},
		{Header: "Many", Question: "Pick some?", MultiSelect: true, Options: []ChatQuestionOption{{Label: "A"}, {Label: "B"}, {Label: "C"}}},
	}
	d := newChatQuestionDraft(questions)
	d.toggle(0, "A", false)
	if got := d.answer(0, questions[0]); got != "A" {
		t.Fatalf("single answer %q", got)
	}
	d.toggle(0, "B", false)
	if got := d.answer(0, questions[0]); got != "B" {
		t.Fatalf("single replacement %q", got)
	}
	d.Other[0] = "  custom  "
	if got := d.answer(0, questions[0]); got != "custom" {
		t.Fatalf("single free text %q", got)
	}

	d.toggle(1, "A", true)
	d.toggle(1, "C", true)
	d.toggle(1, "A", true) // deselect
	if got := d.answer(1, questions[1]); got != "C" {
		t.Fatalf("multi answer %q", got)
	}
	d.Other[1] = "other"
	if got := d.answer(1, questions[1]); got != "C, other" {
		t.Fatalf("multi free text %q", got)
	}

	item := ChatItem{Questions: []ChatQuestion{
		{Question: "Pick one?"},
		{Question: "Pick some?", MultiSelect: true},
	}}
	item.QuestionDraft = newChatQuestionDraft(item.Questions)
	item.QuestionDraft.toggle(0, "A", false)
	if _, ok := item.questionAnswers(); ok {
		t.Fatal("an unanswered question was submitted")
	}
	item.QuestionDraft.toggle(1, "B", true)
	answers, ok := item.questionAnswers()
	if !ok || answers["Pick one?"] != "A" || answers["Pick some?"] != "B" {
		t.Fatalf("answers %+v ok=%v", answers, ok)
	}
}

func TestQuestionSubmitSendsAnswersOnceAndSettles(t *testing.T) {
	a := New("")
	posted := make(chan func(), 2)
	a.post = func(fn func()) { posted <- fn }
	c := a.active()
	s := &questionSession{answers: make(chan questionAnswerCall, 2)}
	c.orch, c.generation = s, 3
	a.onClaudeFor(c, claude.Message{
		Type: "question_request", RequestID: 7, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	c.items[0].QuestionDraft.toggle(0, "A", false)
	a.submitQuestionAnswer(c, c.items[0])
	call := waitQuestionAnswer(t, s.answers)
	if call.requestID != 7 || call.answers["Pick one?"] != "A" {
		t.Fatalf("answer %+v", call)
	}
	if c.items[0].PermissionState != permissionAnswered || c.items[0].QuestionAnswers["Pick one?"] != "A" {
		t.Fatalf("settled card %+v", c.items[0])
	}
	// A settled card cannot be answered twice.
	a.submitQuestionAnswer(c, c.items[0])
	select {
	case extra := <-s.answers:
		t.Fatalf("duplicate answer %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}

	// A failed write restores the draft and says why.
	a.onClaudeFor(c, claude.Message{
		Type: "question_request", RequestID: 8, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick again?", false)},
	})
	c.items[1].QuestionDraft.toggle(0, "B", false)
	failed := &questionSession{answers: make(chan questionAnswerCall, 1), err: errors.New("pipe closed")}
	c.orch = failed
	a.submitQuestionAnswer(c, c.items[1])
	waitQuestionAnswer(t, failed.answers)
	waitCallback(t, posted)
	if c.items[1].PermissionState != permissionPending || c.items[1].PermissionError != "pipe closed" {
		t.Fatalf("failure state %+v", c.items[1])
	}
	if last := c.items[len(c.items)-1]; last.Kind != ChatNotice || !last.IsErr ||
		!strings.Contains(last.Text, "发送回答失败") {
		t.Fatalf("failure notice %+v", c.items)
	}
}

func TestQuestionCardsExpireOnFrameCloseAndStop(t *testing.T) {
	a := New("")
	c := a.active()
	a.onClaudeFor(c, claude.Message{
		Type: "question_request", RequestID: 9, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	a.onClaudeFor(c, claude.Message{Type: "permission_expired", RequestID: 9})
	if c.items[0].PermissionState != permissionExpired {
		t.Fatalf("expiry frame left %q", c.items[0].PermissionState)
	}

	a.onClaudeFor(c, claude.Message{
		Type: "question_request", RequestID: 10, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	a.onChatOrchestratorClosed(c)
	if c.items[1].PermissionState != permissionExpired {
		t.Fatal("sidecar close left a question card pending")
	}

	a.onClaudeFor(c, claude.Message{
		Type: "question_request", RequestID: 11, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	a.stopChat(c)
	found := false
	for _, item := range c.items {
		if item.PermissionID != 11 {
			continue
		}
		found = true
		if item.PermissionState != permissionExpired {
			t.Fatalf("stopping the chat left a question card %q", item.PermissionState)
		}
	}
	if !found {
		t.Fatal("the third question card disappeared")
	}
}

func TestQuestionCardRendersAsAQuestionAndSubmits(t *testing.T) {
	a, chat, tt := composerFixture(t)
	session := &questionSession{answers: make(chan questionAnswerCall, 1)}
	chat.orch = session
	a.mirrorActive(chat)
	a.onClaudeFor(chat, claude.Message{
		Type: "question_request", RequestID: 6, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	tt.Frame()
	for _, text := range []string{"Claude 提问", "Test", "Pick one?", "A", "Choose option A", "B", "其他", "提交"} {
		if !tt.HasText(text) {
			t.Fatalf("question card missing %q: %q", text, tt.Texts())
		}
	}
	for _, text := range []string{"Claude 请求权限", "允许一次", "拒绝", "AskUserQuestion"} {
		if tt.HasText(text) {
			t.Fatalf("question card shows approval text %q: %q", text, tt.Texts())
		}
	}
	cardID := chat.items[0].ID
	if err := tt.Click(fmt.Sprintf("question option %s A", cardID)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("question submit"); err != nil {
		t.Fatal(err)
	}
	call := waitQuestionAnswer(t, session.answers)
	if call.requestID != 6 || call.answers["Pick one?"] != "A" {
		t.Fatalf("answer %+v", call)
	}
	tt.Frame()
	if !tt.HasText("已回答") || !tt.HasText("A") {
		t.Fatalf("settled card lost its answer: %q", tt.Texts())
	}
	if _, ok := tt.Find("question submit"); ok {
		t.Fatal("settled card still offers submit")
	}
}

func TestQuestionCardFreeTextIsAnAnswer(t *testing.T) {
	a, chat, tt := composerFixture(t)
	a.onClaudeFor(chat, claude.Message{
		Type: "question_request", RequestID: 5, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	tt.Frame()
	other := fmt.Sprintf("question other %s 0", chat.items[0].ID)
	if _, ok := tt.Find(other); !ok {
		t.Fatalf("free-text input missing: %q", tt.Texts())
	}
	if err := tt.Click(other); err != nil {
		t.Fatal(err)
	}
	tt.Type("自定义")
	tt.Frame()
	if got := chat.items[0].QuestionDraft.Other[0]; got != "自定义" {
		t.Fatalf("free text %q", got)
	}
	if _, ok := chat.items[0].questionAnswers(); !ok {
		t.Fatal("free text did not make the card answerable")
	}
}

func TestQuestionNotificationNamesTheHeader(t *testing.T) {
	a := New("")
	first := a.active()
	background := newChatState("background", "")
	a.chats = append(a.chats, background)
	a.selectChat(background.meta.ID)
	a.onClaudeFor(first, claude.Message{
		Type: "question_request", RequestID: 12, ToolName: "AskUserQuestion",
		Questions: []claude.Question{testQuestion("Pick one?", false)},
	})
	if len(a.notices) == 0 || !strings.Contains(a.notices[len(a.notices)-1].text, "Claude 提问：Test") {
		t.Fatalf("notification %+v", a.notices)
	}
}
