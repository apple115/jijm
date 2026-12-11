package app

import (
	"strings"
	"testing"
)

func TestModelStatusDoesNotReportAliasAsDifferent(t *testing.T) {
	a, chat, _ := composerFixture(t)
	chat.meta.Model = "sonnet"
	chat.currentModel = "claude-sonnet-resolved"
	_, tip := a.modelStatus(chat)
	if strings.Contains(tip, "SDK 当前值") {
		t.Fatalf("alias and its resolved id reported as a difference: %q", tip)
	}

	chat.meta.Model = ""
	a.cfg.Model = ""
	_, tip = a.modelStatus(chat)
	if !strings.Contains(tip, "SDK 当前值") {
		t.Fatalf("actual model hidden for the default selection: %q", tip)
	}
}
