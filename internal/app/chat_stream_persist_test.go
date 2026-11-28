package app

import (
	"testing"

	"jijm/internal/chatengine"
)

func TestEngineTextFinalPersistsDeltaTail(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	const (
		turn  = "turn-tail"
		reply = "as:codex:" + turn + ":msg-1"
	)
	a.applyEngineEventFor(c, &chatengine.Event{
		Kind: chatengine.TextDelta, TurnID: turn, ReplyID: reply, Text: "测了，",
	}, "")
	a.applyEngineEventFor(c, &chatengine.Event{
		Kind: chatengine.TextDelta, TurnID: turn, ReplyID: reply, Text: "这是最后一截。",
	}, "")
	a.applyEngineEventFor(c, &chatengine.Event{
		Kind: chatengine.TextFinal, TurnID: turn, ReplyID: reply, Text: "测了，这是最后一截。",
	}, "")

	items := loadChatDocItems(t, svc, c.meta.ID)
	if len(items) != 1 || items[0].Text != "测了，这是最后一截。" {
		t.Fatalf("stored items = %+v, want the complete final text", items)
	}
}
