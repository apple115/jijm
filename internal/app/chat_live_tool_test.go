package app

import (
	"testing"
)

func TestChatLiveToolID(t *testing.T) {
	tool := func(id string, done bool) ChatItem {
		return ChatItem{ID: id, Kind: ChatTool, ToolName: "Bash", ToolDetail: id, ToolDone: done}
	}
	cases := []struct {
		name    string
		items   []ChatItem
		working bool
		want    string
	}{
		{"newest call", []ChatItem{tool("tool:1", false)}, true, "tool:1"},
		{"newest call of a run", []ChatItem{tool("tool:1", true), tool("tool:2", false)}, true, "tool:2"},
		{"notice keeps the edge", []ChatItem{tool("tool:1", false), {ID: "n1", Kind: ChatNotice}}, true, "tool:1"},
		{"resolved approval keeps the edge", []ChatItem{tool("tool:1", false), {ID: "p1", Kind: ChatPermission, PermissionState: "allowed"}}, true, "tool:1"},
		{"pending approval ends the edge", []ChatItem{tool("tool:1", false), {ID: "p1", Kind: ChatPermission, PermissionState: permissionPending}}, true, ""},
		{"newer reply ends the edge", []ChatItem{tool("tool:1", false), {ID: "a1", Kind: ChatAssistant, Text: "ok"}}, true, ""},
		{"newer message ends the edge", []ChatItem{tool("tool:1", false), {ID: "u1", Kind: ChatUser, Text: "next"}}, true, ""},
		{"subagent rows stay hidden", []ChatItem{tool("tool:1", false), {ID: "tool:2", Kind: ChatTool, Subagent: true}}, true, "tool:1"},
		{"idle chat", []ChatItem{tool("tool:1", false)}, false, ""},
		{"no rows", nil, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatLiveToolID(tc.items, tc.working); got != tc.want {
				t.Fatalf("live tool = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChatToolStateLabelNeedsLiveness(t *testing.T) {
	open := ChatItem{ID: "tool:1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "grpcurl"}
	if got := chatToolStateLabel(open, true); got != "Running" {
		t.Fatalf("live label = %q", got)
	}
	if got := chatToolStateLabel(open, false); got != "Unknown status" {
		t.Fatalf("ended label = %q", got)
	}
	if got := chatToolStateLabel(ChatItem{Kind: ChatTool, ToolUnknown: true}, false); got != "Unknown status" {
		t.Fatalf("replayed label = %q", got)
	}
	if got := chatToolStateLabel(ChatItem{Kind: ChatTool, ToolDone: true, ToolOK: true}, true); got != "" {
		t.Fatalf("success label = %q", got)
	}
	if got := chatToolStateLabel(ChatItem{Kind: ChatTool, ToolDone: true}, true); got != "Failed" {
		t.Fatalf("failure label = %q", got)
	}
}

func countText(texts []string, want string) int {
	n := 0
	for _, text := range texts {
		if text == want {
			n++
		}
	}
	return n
}
