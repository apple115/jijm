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

func TestClaudeCompactionSummaryBecomesFinalText(t *testing.T) {
	var events ClaudeEvents
	for _, frame := range []string{
		`{"type":"user","uuid":"c1","isCompactSummary":true,"message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context."}}`,
		`{"type":"user","uuid":"c2","isCompactSummary":true,"message":{"role":"user","content":[{"type":"text","text":"Summary:\n1. Primary Request and Intent"}]}}`,
	} {
		got := events.Translate(claude.Message{Type: "event", Event: json.RawMessage(frame)})
		if len(got) != 1 || got[0].Kind != TextFinal || got[0].Text == "" || got[0].Subagent {
			t.Fatalf("compaction frame %s = %+v", frame, got)
		}
	}
	plain := events.Translate(claude.Message{Type: "event", Event: json.RawMessage(`{"type":"user","uuid":"u1","message":{"role":"user","content":"hello"}}`)})
	if len(plain) != 0 {
		t.Fatalf("a person's message became a reply: %+v", plain)
	}
}

func TestClaudeFlushAndToolStructured(t *testing.T) {
	var events ClaudeEvents
	read := func(frame string) []Event {
		return events.Translate(claude.Message{Type: "event", Event: json.RawMessage(frame)})
	}
	read(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}`)
	flush := read(`{"type":"stream_event","event":{"type":"content_block_stop","index":2}}`)
	if len(flush) != 1 || flush[0].Kind != TextFlush || flush[0].ReplyID != "as:m1:b2" {
		t.Fatalf("flush = %+v", flush)
	}
	single := read(`{"type":"user","uuid":"u1","tool_use_result":{"ok":true},"message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"done"}]}}`)
	if len(single) != 1 || single[0].Kind != ToolEnd || string(single[0].Structured) != `{"ok":true}` {
		t.Fatalf("single tool result = %+v", single)
	}
	mixed := read(`{"type":"user","uuid":"u2","tool_use_result":{"ok":true},"message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{}},{"type":"tool_result","tool_use_id":"t1","content":"done"}]}}`)
	if len(mixed) != 2 || mixed[1].Kind != ToolEnd || len(mixed[1].Structured) != 0 {
		t.Fatalf("mixed tool results = %+v", mixed)
	}
	end := events.Translate(claude.Message{Type: "turn_end", IsError: true, Subtype: "error", SessionID: "s1", Errors: []string{"a", "b"}})
	if len(end) != 1 || end[0].Kind != TurnEnd || end[0].Status != Failed || end[0].Error != "a\nb" {
		t.Fatalf("turn end = %+v", end)
	}
	after := read(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"late"}}}`)
	if len(after) != 0 {
		t.Fatalf("delta after turn end = %+v", after)
	}
}
