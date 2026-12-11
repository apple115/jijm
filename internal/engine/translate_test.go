package engine

import (
	"encoding/json"
	"slices"
	"testing"

	"jijm/internal/claude"
	"jijm/internal/model"
)

func TestClaudeTranslatorMapsRawFrames(t *testing.T) {
	translator := &claudeTranslator{}

	events := translator.event(json.RawMessage(`{"type":"assistant","uuid":"u1","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"hello"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`))
	if len(events) != 2 {
		t.Fatalf("assistant events = %+v", events)
	}
	if events[0].Kind != TextFinal || events[0].ReplyID != "as:m1:0" || events[0].Text != "hello" {
		t.Fatalf("text event = %+v", events[0])
	}
	if events[1].Kind != ToolStart || events[1].ToolID != "t1" || events[1].ToolName != "Bash" || string(events[1].Data) != `{"command":"ls"}` {
		t.Fatalf("tool event = %+v", events[1])
	}

	events = translator.event(json.RawMessage(`{"type":"user","uuid":"u2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`))
	if len(events) != 1 || events[0].Kind != ToolEnd || events[0].ToolID != "t1" || events[0].Status != Completed || string(events[0].Data) != `"ok"` {
		t.Fatalf("tool result = %+v", events)
	}

	events = translator.event(json.RawMessage(`{"type":"user","uuid":"c1","isCompactSummary":true,"message":{"role":"user","content":"summary"}}`))
	if len(events) != 1 || events[0].Kind != TextFinal || events[0].ReplyID != "compact:c1" || events[0].Text != "summary" {
		t.Fatalf("compact summary = %+v", events)
	}

	events = translator.event(json.RawMessage(`{"type":"result","is_error":true,"result":"boom"}`))
	if len(events) != 1 || events[0].Kind != Error || events[0].Scope != "models" || events[0].Error != "boom" {
		t.Fatalf("result error = %+v", events)
	}
	if translator.result != "boom" {
		t.Fatalf("result fallback = %q", translator.result)
	}

	events = translator.event(json.RawMessage(`{"type":"control_request","request_id":"perm-9","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm"}}}`))
	if len(events) != 1 || events[0].Kind != PermissionRequest || events[0].RequestID == 0 || events[0].ToolName != "Bash" {
		t.Fatalf("permission request = %+v", events)
	}
	if pending, ok := translator.control[events[0].RequestID]; !ok || pending.requestID != "perm-9" {
		t.Fatalf("pending control = %+v", translator.control)
	}
}

func TestClaudeTranslatorReplyIDMatchesAcrossThinking(t *testing.T) {
	translator := &claudeTranslator{}

	frames := []string{
		`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":0}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}}`,
		`{"type":"assistant","uuid":"t1","message":{"id":"m1","content":[{"type":"thinking","thinking":"plan"}]}}`,
		`{"type":"stream_event","event":{"type":"content_block_start","index":1}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"好"}}}`,
		`{"type":"assistant","uuid":"u1","message":{"id":"m1","content":[{"type":"text","text":"好"}]}}`,
	}
	var delta, final *Event
	for _, raw := range frames {
		for _, event := range translator.event(json.RawMessage(raw)) {
			event := event
			switch event.Kind {
			case TextDelta:
				delta = &event
			case TextFinal:
				final = &event
			}
		}
	}
	if delta == nil || final == nil {
		t.Fatalf("missing events: delta=%+v final=%+v", delta, final)
	}
	if delta.ReplyID != final.ReplyID {
		t.Fatalf("delta ReplyID %q != final ReplyID %q; the streamed row would not be replaced", delta.ReplyID, final.ReplyID)
	}
}

func TestNativeTranslateMapsEngineMessages(t *testing.T) {
	events := nativeTranslate(claude.Message{Type: "engine_session", SessionID: "native-1"})
	if len(events) != 1 || events[0].Kind != Started || events[0].SessionID != "native-1" || !events[0].EngineSession {
		t.Fatalf("engine_session = %+v", events)
	}

	events = nativeTranslate(claude.Message{Type: "engine_event", EngineEvent: &model.ChatEvent{
		Kind: model.TextFinal, ReplyID: "pi-turn-1", Text: "hi",
	}})
	if len(events) != 1 || events[0].Kind != TextFinal || events[0].ReplyID != "as:pi-turn-1:0" || events[0].Text != "hi" {
		t.Fatalf("engine_event = %+v", events)
	}

	events = nativeTranslate(claude.Message{Type: "turn_end", IsError: true, Subtype: "error", Errors: []string{"failed"}})
	if len(events) != 1 || events[0].Kind != Ended || !events[0].IsError || events[0].Subtype != "error" || !slices.Equal(events[0].Errors, []string{"failed"}) {
		t.Fatalf("turn_end = %+v", events)
	}

	events = nativeTranslate(claude.Message{Type: "error", Scope: "models", Error: "bad model"})
	if len(events) != 1 || events[0].Kind != Error || events[0].Scope != "models" {
		t.Fatalf("scoped error = %+v", events)
	}

	events = nativeTranslate(claude.Message{Type: "error", Error: "notice"})
	if len(events) != 1 || events[0].Kind != Notice || events[0].Text != "notice" {
		t.Fatalf("notice = %+v", events)
	}
}

func TestPermissionEventParsesPayload(t *testing.T) {
	events := (&claudeTranslator{}).translate(claude.Message{
		Type:      "permission_request",
		RequestID: 7,
		Payload:   json.RawMessage(`{"tool_name":"Bash","input":{"command":"ls"},"reason":"needs approval"}`),
	})
	if len(events) != 1 {
		t.Fatalf("permission events = %+v", events)
	}
	event := events[0]
	if event.Kind != PermissionRequest || event.RequestID != 7 || event.ToolName != "Bash" || event.Note != "needs approval" {
		t.Fatalf("permission event = %+v", event)
	}
	if string(event.Data) != `{"command":"ls"}` {
		t.Fatalf("permission input = %s", event.Data)
	}
}

func TestEffortChoicesUseSelectedModel(t *testing.T) {
	models := []Model{
		{Value: "a", Efforts: []string{"low", "high"}},
		{Value: "b", Efforts: []string{"medium"}, Default: true},
	}
	if got := EffortChoices(models, "a"); !slices.Equal(got, []string{"", "low", "high"}) {
		t.Fatalf("model a efforts = %v", got)
	}
	if got := EffortChoices(models, ""); !slices.Equal(got, []string{"", "medium"}) {
		t.Fatalf("default efforts = %v", got)
	}
	if got := EffortChoices(models, "missing"); got != nil {
		t.Fatalf("missing model efforts = %v", got)
	}
}

type fakeControlResponder struct {
	requestID string
	response  any
}

func (f *fakeControlResponder) RespondControl(requestID string, response any) error {
	f.requestID = requestID
	f.response = response
	return nil
}

func TestClaudeTranslatorAnswerForwardsUpdatedInput(t *testing.T) {
	responder := &fakeControlResponder{}
	translator := &claudeTranslator{
		model:   responder,
		control: map[int]claudeControl{},
	}

	events := translator.event(json.RawMessage(`{"type":"control_request","request_id":"perm-q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which?","options":[{"label":"A"},{"label":"B"}]}]}}}`))
	if len(events) != 1 || events[0].Kind != PermissionRequest || events[0].ToolName != "AskUserQuestion" {
		t.Fatalf("events = %+v", events)
	}
	reqID := events[0].RequestID

	if err := translator.answer(reqID, map[string]string{"Which?": "  "}); err != ErrUnsupported {
		t.Fatalf("empty answer err = %v, want ErrUnsupported", err)
	}
	if err := translator.answer(reqID, map[string]string{"Which?": "A"}); err != nil {
		t.Fatalf("answer err = %v", err)
	}
	if responder.requestID != "perm-q1" {
		t.Fatalf("responder.requestID = %q, want perm-q1", responder.requestID)
	}
	payload, ok := responder.response.(map[string]any)
	if !ok || payload["behavior"] != "allow" {
		t.Fatalf("response = %#v", responder.response)
	}
	updated, ok := payload["updatedInput"].(map[string]any)
	if !ok {
		t.Fatalf("updatedInput = %#v", payload["updatedInput"])
	}
	if _, hasQuestions := updated["questions"]; !hasQuestions {
		t.Fatalf("updatedInput missing original questions: %#v", updated)
	}
	answers, ok := updated["answers"].(map[string]string)
	if !ok || answers["Which?"] != "A" {
		t.Fatalf("updatedInput answers = %#v", updated["answers"])
	}
}
