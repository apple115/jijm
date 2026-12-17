package hostcore

import (
	"encoding/json"
	"testing"

	"jijm/internal/core"
)

func TestProjectChatItemCarriesToolInput(t *testing.T) {
	item := core.ChatItem{
		ID:         "tool-1",
		Kind:       core.ChatTool,
		ToolName:   "Bash",
		ToolDetail: "ls -la",
		ToolInput:  json.RawMessage(`{"command":"ls -la"}`),
	}
	got := projectChatItem(item)
	if string(got.ToolInput) != `{"command":"ls -la"}` {
		t.Fatalf("ToolInput = %q", got.ToolInput)
	}
	if got.ToolDetail != "ls -la" {
		t.Fatalf("ToolDetail = %q", got.ToolDetail)
	}
}

func TestProjectChatItemDropsNullToolInput(t *testing.T) {
	for _, raw := range []json.RawMessage{nil, json.RawMessage("null"), json.RawMessage(" null ")} {
		got := projectChatItem(core.ChatItem{Kind: core.ChatTool, ToolName: "Read", ToolInput: raw})
		if len(got.ToolInput) != 0 {
			t.Fatalf("ToolInput %q projected as %q, want empty", raw, got.ToolInput)
		}
	}
}
