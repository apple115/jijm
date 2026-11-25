package core

import "strings"

func NewChatQuestionDraft(questions []ChatQuestion) ChatQuestionDraft {
	return ChatQuestionDraft{
		Selected: make([][]string, len(questions)),
		Other:    make([]string, len(questions)),
	}
}

// Toggle selects or deselects one option. Single-select replaces, a
// multi-select question toggles.
func (d *ChatQuestionDraft) Toggle(index int, label string, multi bool) {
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

// Answer builds one question's answer string. Free text wins for a
// single-select question and is appended for a multi-select one; multiple
// labels are comma-separated, as the tool schema expects.
func (d ChatQuestionDraft) Answer(index int, q ChatQuestion) string {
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

// QuestionAnswers returns every answer and whether the card is ready to
// submit. Every question needs a non-empty answer: the tool treats a
// missing one as unanswered.
func (item ChatItem) CollectedAnswers() (map[string]string, bool) {
	if len(item.Questions) == 0 {
		return nil, false
	}
	answers := make(map[string]string, len(item.Questions))
	for i, q := range item.Questions {
		answer := item.QuestionDraft.Answer(i, q)
		if strings.TrimSpace(answer) == "" {
			return nil, false
		}
		answers[q.Question] = answer
	}
	return answers, true
}

func (item ChatItem) QuestionsReady() bool {
	_, ok := item.CollectedAnswers()
	return ok
}
