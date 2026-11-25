package chatengine

import (
	"encoding/json"
	"testing"

	"jijm/internal/claude"
)

func TestClaudeProjectsTextAndFinalToTheSameReply(t *testing.T) {
	var events ClaudeEvents
	read := func(frame string) []Event {
		return events.Translate(claude.Message{Type: "event", Event: json.RawMessage(frame)})
	}
	read(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m123"}}}`)
	delta := read(`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hello"}}}`)
	if len(delta) != 1 || delta[0].Kind != TextDelta || delta[0].Text != "Hello" {
		t.Fatalf("delta = %+v", delta)
	}
	final := read(`{"type":"assistant","uuid":"frame","message":{"id":"m123","content":[{"type":"thinking"},{"type":"text","text":"Hello world"}]}}`)
	if len(final) != 1 || final[0].Kind != TextFinal || final[0].ReplyID != delta[0].ReplyID || final[0].Text != "Hello world" {
		t.Fatalf("final = %+v; delta = %+v", final, delta)
	}
	end := events.Translate(claude.Message{Type: "turn_end", Subtype: "success", SessionID: "session"})
	if len(end) != 1 || end[0].Kind != TurnEnd || end[0].Status != Completed || end[0].SessionID != "session" {
		t.Fatalf("terminal event = %+v", end)
	}
}
