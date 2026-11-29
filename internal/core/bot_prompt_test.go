package core

import (
	"strings"
	"testing"
)

func TestBotPromptAdvertisesSelfScheduledWork(t *testing.T) {
	prompt := BotPrompt(BotPromptParts{})
	for _, want := range []string{
		"- wait: args",
		"goal.check",
		"Every run must end with a next step",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt does not contain %q", want)
		}
	}
}
