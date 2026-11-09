package main

import (
	"errors"
	"testing"

	"jijm/internal/remote"
)

func fixtureQuestionCard(t *testing.T, b *fixtureBackend) remote.ChatItem {
	t.Helper()
	chat, err := b.Chat("answer-question")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range chat.Items {
		if item.ID == "question-card" {
			return item
		}
	}
	t.Fatal("question-card missing")
	return remote.ChatItem{}
}

func TestFixtureAnswerQuestionSettlesTheCard(t *testing.T) {
	b := newFixtureBackend()
	t.Cleanup(b.computer.close)

	answers := map[string]string{
		"这次先改哪一块？":  "两者都改",
		"还需要补哪些验证？": "窄窗口截图, 单元测试",
	}
	if err := b.AnswerQuestion("answer-question", 1, answers); err != nil {
		t.Fatal(err)
	}

	card := fixtureQuestionCard(t, b)
	if card.PermissionState != "answered" || card.PermissionID != 1 {
		t.Fatalf("card = %+v", card)
	}
	if len(card.QuestionAnswers) != 2 || card.QuestionAnswers["这次先改哪一块？"] != "两者都改" ||
		card.QuestionAnswers["还需要补哪些验证？"] != "窄窗口截图, 单元测试" {
		t.Fatalf("answers = %+v", card.QuestionAnswers)
	}

	chat, err := b.Chat("answer-question")
	if err != nil {
		t.Fatal(err)
	}
	last := chat.Items[len(chat.Items)-1]
	if last.Kind != "notice" || last.Text != "已回答提问" {
		t.Fatalf("notice = %+v", last)
	}
	if chat.Version != 2 {
		t.Fatalf("chat version = %d, want 2", chat.Version)
	}

	// The card can be answered only once.
	if err := b.AnswerQuestion("answer-question", 1, answers); !errors.Is(err, remote.ErrStale) {
		t.Fatalf("second answer error = %v", err)
	}
}

func TestFixtureAnswerQuestionRejectsBadRequests(t *testing.T) {
	b := newFixtureBackend()
	t.Cleanup(b.computer.close)

	valid := map[string]string{
		"这次先改哪一块？":  "聊天布局",
		"还需要补哪些验证？": "单元测试",
	}
	if err := b.AnswerQuestion("missing", 1, valid); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("unknown chat error = %v", err)
	}
	// refine-workspace's PermissionID 1 is the ordinary approval card.
	if err := b.AnswerQuestion("refine-workspace", 1, valid); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("non-question row error = %v", err)
	}
	for _, answers := range []map[string]string{
		{"这次先改哪一块？": "聊天布局"},
		{"这次先改哪一块？": "聊天布局", "还需要补哪些验证？": "  "},
		{"这次先改哪一块？": "聊天布局", "还需要补哪些验证？": "单元测试", "多余的键": "x"},
		{},
	} {
		if err := b.AnswerQuestion("answer-question", 1, answers); !errors.Is(err, remote.ErrStale) {
			t.Fatalf("answers %+v error = %v", answers, err)
		}
	}
	// approval.resolve must not allow or deny a question card either.
	if err := b.ResolveApproval("answer-question", 1, true); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("approval on a question card = %v", err)
	}

	// Every rejection left the card pending and untouched.
	card := fixtureQuestionCard(t, b)
	if card.PermissionState != "pending" || len(card.QuestionAnswers) != 0 {
		t.Fatalf("card after rejects = %+v", card)
	}
	if chat, err := b.Chat("answer-question"); err != nil || chat.Version != 1 {
		t.Fatalf("version after rejects = %d err=%v", chat.Version, err)
	}
}
