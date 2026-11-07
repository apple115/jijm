package app

import (
	"context"
	"testing"
)

func TestChatHeaderShowsPermissionModeControl(t *testing.T) {
	_, chat, tt := composerFixture(t)
	chat.meta.Mode = "plan"
	tt.Frame()
	header, ok := tt.Find("chat header")
	if !ok {
		t.Fatalf("chat header missing: %q", tt.Texts())
	}
	control, ok := tt.Find("permission mode")
	if !ok {
		t.Fatalf("permission mode control missing: %q", tt.Texts())
	}
	if control.Y < header.Y || control.Y+control.H > header.Y+header.H {
		t.Fatalf("control %+v outside header %+v", control, header)
	}
	inspector, ok := tt.Find("toggle inspector")
	if !ok || control.X >= inspector.X {
		t.Fatalf("control %+v should sit before inspector %+v", control, inspector)
	}
	if !tt.HasText("计划") {
		t.Fatalf("header label missing plan: %q", tt.Texts())
	}
}

func TestPermissionModeLabelMapping(t *testing.T) {
	labels := permissionModeLabels()
	if len(labels) != len(permissionModeChoices) {
		t.Fatalf("labels %q for %q", labels, permissionModeChoices)
	}
	for i, choice := range permissionModeChoices {
		if labels[i] != permissionModeName(choice) {
			t.Fatalf("label %d = %q, want %q", i, labels[i], permissionModeName(choice))
		}
		value, ok := permissionModeValue(labels[i])
		if !ok || value != choice {
			t.Fatalf("label %q resolved to %q, %v; want %q", labels[i], value, ok, choice)
		}
	}
	for _, label := range []string{"", "bypassPermissions", "仅hc", "询问 ", "unknown"} {
		if value, ok := permissionModeValue(label); ok {
			t.Fatalf("unknown label %q resolved to %q", label, value)
		}
	}
}

func TestChatHeaderPermissionModeSelectionPersists(t *testing.T) {
	a, chat, tt := composerFixture(t)
	tt.Frame()
	if !tt.HasText("仅 hc") {
		t.Fatalf("default label missing: %q", tt.Texts())
	}
	a.setChatPermissionMode(chat, "default")
	tt.Frame()
	if !tt.HasText("询问") {
		t.Fatalf("header did not show 询问: %q", tt.Texts())
	}
	store := &chatDocStore{}
	if _, err := SaveChats(context.Background(), store, a.chatMetas(), 0, nil); err != nil {
		t.Fatal(err)
	}
	chats, _, err := LoadChats(context.Background(), store)
	if err != nil || len(chats) != 1 || chats[0].Mode != "default" {
		t.Fatalf("saved %+v: %v", chats, err)
	}
}
