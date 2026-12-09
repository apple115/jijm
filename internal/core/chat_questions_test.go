package core

import (
	"encoding/json"
	"testing"
)

func TestParseChatQuestions(t *testing.T) {
	raw := json.RawMessage(`{
		"questions": [
			{
				"header": " 形式 ",
				"question": " 选哪种提问形式？ ",
				"multiSelect": false,
				"options": [
					{"label": " 直接提问 ", "description": " 一句话 "},
					{"label": "   ", "description": "ignored"},
					{"label": "选择题", "description": "带选项"}
				]
			},
			{
				"header": "空选项",
				"question": "没有选项会被忽略",
				"options": []
			},
			{
				"question": "   ",
				"options": [{"label": "a"}]
			}
		]
	}`)

	got := ParseChatQuestions(raw)
	if len(got) != 2 {
		t.Fatalf("len(ParseChatQuestions) = %d, want 2 (%+v)", len(got), got)
	}
	q := got[0]
	if q.Header != "形式" || q.Question != "选哪种提问形式？" || q.MultiSelect {
		t.Fatalf("question = %+v", q)
	}
	if len(q.Options) != 2 {
		t.Fatalf("len(options) = %d, want 2 (%+v)", len(q.Options), q.Options)
	}
	if q.Options[0].Label != "直接提问" || q.Options[0].Description != "一句话" {
		t.Fatalf("option[0] = %+v", q.Options[0])
	}
	if q.Options[1].Label != "选择题" || q.Options[1].Description != "带选项" {
		t.Fatalf("option[1] = %+v", q.Options[1])
	}
	if got[1].Header != "空选项" || got[1].Question != "没有选项会被忽略" || len(got[1].Options) != 0 {
		t.Fatalf("free-text question = %+v", got[1])
	}

	if invalid := ParseChatQuestions(json.RawMessage(`not json`)); invalid != nil {
		t.Fatalf("expected nil for invalid json, got %+v", invalid)
	}
}
