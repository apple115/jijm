package core

import "strings"

// NormalizeAnswers validates the answers to one question card: every question
// must be answered by its own text, each value is trimmed, and no key outside
// the card may appear. ok is false when the card has no questions, nothing was
// answered, or the set does not match it exactly; the returned map is then nil
// and the card stays pending.
func NormalizeAnswers(questions []ChatQuestion, answers map[string]string) (map[string]string, bool) {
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
