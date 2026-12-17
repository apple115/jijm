package app

import (
	"encoding/json"
	"strings"
	"testing"

	"jijm/internal/remote"
)

func TestChatToolExpandedInputNormalizesNull(t *testing.T) {
	item := ChatItem{
		Kind:       ChatTool,
		ToolName:   "Bash",
		ToolDetail: "ls -la",
		ToolInput:  json.RawMessage("null"),
	}
	if got := chatToolExpandedInput(item); got != "ls -la" {
		t.Fatalf("expanded input = %q, want ls -la", got)
	}
	if got := chatToolRawInput(ChatItem{ToolName: "Read", ToolInput: json.RawMessage("null")}); got != "" {
		t.Fatalf("raw null input = %q, want empty", got)
	}
}

func TestChatToolExpandedInputPrettyJSONFromWire(t *testing.T) {
	item := ChatItem{
		Kind:      ChatTool,
		ToolName:  "Read",
		ToolInput: json.RawMessage(`{"file_path":"/tmp/x","offset":10}`),
	}
	got := chatToolExpandedInput(item)
	if !strings.Contains(got, "\n  \"file_path\": \"/tmp/x\"") || !strings.Contains(got, "\"offset\": 10") {
		t.Fatalf("expanded input = %q", got)
	}
}

func TestRemoteRowCarriesToolInput(t *testing.T) {
	link := &remoteChatLink{}
	row := link.remoteRow(remote.ChatItem{
		ID:        "r1",
		Kind:      "tool",
		ToolName:  "Write",
		ToolInput: json.RawMessage(`{"path":"/tmp/a","content":"hello"}`),
	})
	if string(row.ToolInput) != `{"path":"/tmp/a","content":"hello"}` {
		t.Fatalf("ToolInput = %q", row.ToolInput)
	}
	nullRow := link.remoteRow(remote.ChatItem{ID: "r2", Kind: "tool", ToolInput: json.RawMessage("null")})
	if len(nullRow.ToolInput) != 0 {
		t.Fatalf("null ToolInput = %q, want empty", nullRow.ToolInput)
	}
}
