package app

import (
	"testing"

	"jijm/internal/claude"
)

func TestSynthesizedBotRepliesKeepSeparateRows(t *testing.T) {
	a := New("")
	c := a.active()
	if c == nil {
		t.Fatal("no active chat")
	}
	applyReplyEvent(a, c, claude.SynthesizeAssistantEvent("first reply", "sonnet", nil))
	applyReplyEvent(a, c, claude.SynthesizeAssistantEvent("second reply", "sonnet", nil))

	var rows []ChatItem
	seen := make(map[string]bool)
	for _, item := range c.items {
		if item.Kind != ChatAssistant {
			continue
		}
		if seen[item.ID] {
			t.Fatalf("two replies share the row id %q", item.ID)
		}
		seen[item.ID] = true
		rows = append(rows, item)
	}
	if len(rows) != 2 {
		t.Fatalf("two replies produced %d assistant rows: %+v", len(rows), rows)
	}
	if rows[0].Text != "first reply" || rows[1].Text != "second reply" {
		t.Fatalf("reply rows = %q, %q", rows[0].Text, rows[1].Text)
	}
}
