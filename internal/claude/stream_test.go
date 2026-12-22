package claude

import (
	"encoding/json"
	"testing"
)

func TestStreamParserFacts(t *testing.T) {
	var parser StreamParser
	read := func(frame string) []StreamFact {
		return parser.Parse(Message{Type: "event", Event: json.RawMessage(frame)})
	}
	if got := read(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}`); got != nil {
		t.Fatalf("message_start facts = %+v", got)
	}
	read(`{"type":"stream_event","event":{"type":"content_block_start","index":1}}`)
	delta := read(`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hi"}}}`)
	if len(delta) != 1 || delta[0].Kind != StreamTextDelta || delta[0].MessageID != "m1" || delta[0].Index != 1 || delta[0].Text != "Hi" {
		t.Fatalf("delta facts = %+v", delta)
	}
	flush := read(`{"type":"stream_event","event":{"type":"content_block_stop","index":1}}`)
	if len(flush) != 1 || flush[0].Kind != StreamTextFlush || flush[0].MessageID != "m1" || flush[0].Index != 1 {
		t.Fatalf("flush facts = %+v", flush)
	}
	final := read(`{"type":"assistant","uuid":"u1","message":{"id":"m1","content":[{"type":"text","text":"Hi there"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`)
	if len(final) != 2 || final[0].Kind != StreamTextFinal || final[0].BlockIndex != 0 || final[0].BlockCount != 2 || final[0].StreamIndex != 1 || !final[0].StreamKnown {
		t.Fatalf("final facts = %+v", final)
	}
	if final[1].Kind != StreamToolStart || final[1].ToolID != "t1" || final[1].ToolName != "Bash" || string(final[1].Data) != `{"command":"ls"}` {
		t.Fatalf("tool_start fact = %+v", final[1])
	}
	result := read(`{"type":"user","uuid":"u2","tool_use_result":{"ok":true},"message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"done","is_error":true}]}}`)
	if len(result) != 1 || result[0].Kind != StreamToolEnd || result[0].ToolID != "t1" || !result[0].IsError || string(result[0].Structured) != `{"ok":true}` {
		t.Fatalf("tool_end facts = %+v", result)
	}
	compact := read(`{"type":"user","uuid":"c1","isCompactSummary":true,"message":{"content":"summary"}}`)
	if len(compact) != 1 || compact[0].Kind != StreamTextFinal || !compact[0].Compact || compact[0].UUID != "c1" || compact[0].Text != "summary" {
		t.Fatalf("compact facts = %+v", compact)
	}
	user := read(`{"type":"user","uuid":"u3","message":{"content":[{"type":"text","text":"hello"}]}}`)
	if len(user) != 1 || user[0].Kind != StreamUserText || user[0].Text != "hello" {
		t.Fatalf("user facts = %+v", user)
	}
	control := read(`{"type":"control_request","request_id":"perm-9","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm"}}}`)
	if len(control) != 1 || control[0].Kind != StreamControlRequest || control[0].ControlID != "perm-9" || control[0].ToolName != "Bash" {
		t.Fatalf("control facts = %+v", control)
	}
	res := read(`{"type":"result","is_error":true,"result":" boom "}`)
	if len(res) != 1 || res[0].Kind != StreamResult || res[0].Text != "boom" || !res[0].IsError {
		t.Fatalf("result facts = %+v", res)
	}
	lc := read(`{"type":"command_lifecycle","command_uuid":"cmd-1","state":"started","wakeup_source":"loop_wakeup"}`)
	if len(lc) != 1 || lc[0].Kind != StreamTurnStart || lc[0].Subtype != "loop_wakeup" {
		t.Fatalf("command_lifecycle facts = %+v", lc)
	}
	if ignored := read(`{"type":"command_lifecycle","command_uuid":"cmd-1","state":"completed"}`); len(ignored) != 0 {
		t.Fatalf("non-started command_lifecycle should be ignored: %+v", ignored)
	}
}

func TestParseMessagePermissionAndTurnEnd(t *testing.T) {
	facts := ParseMessage(Message{
		Type:      "question_request",
		RequestID: 7,
		Payload:   json.RawMessage(`{"tool_name":"Bash","input":{"command":"ls"},"reason":"why"}`),
	})
	if len(facts) != 1 || facts[0].Kind != StreamPermissionRequest || facts[0].RequestID != 7 || facts[0].ToolName != "Bash" || facts[0].Note != "why" || string(facts[0].Data) != `{"command":"ls"}` {
		t.Fatalf("permission facts = %+v", facts)
	}
	facts = ParseMessage(Message{Type: "turn_end", SessionID: "s1", IsError: true, Subtype: "error", Errors: []string{"a", "b"}})
	if len(facts) != 1 || facts[0].Kind != StreamTurnEnd || facts[0].SessionID != "s1" || !facts[0].IsError || facts[0].Subtype != "error" || len(facts[0].Errors) != 2 {
		t.Fatalf("turn_end facts = %+v", facts)
	}
	if got := ParseMessage(Message{Type: "event", Event: json.RawMessage(`{"type":"assistant"}`)}); got != nil {
		t.Fatalf("stateless event facts = %+v", got)
	}
}
