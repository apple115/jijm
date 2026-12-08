package app

import (
	"testing"
	"time"
)

func TestArchiveChatFromSidebarEmitsUndoToastAndRestores(t *testing.T) {
	a := New("")
	c1 := &chatState{meta: Chat{ID: "c1", Title: "Alpha", Created: 1, Updated: 10}}
	c2 := &chatState{meta: Chat{ID: "c2", Title: "Beta", Created: 2, Updated: 20}}
	a.chats = []*chatState{c1, c2}
	a.activeChatID = "c2"

	a.archiveChatFromSidebar(c2)

	if !chatArchived(c2) {
		t.Fatalf("expected c2 to be archived immediately")
	}
	if a.activeChatID != "c1" {
		t.Fatalf("expected activeChatID to fall back to c1, got %q", a.activeChatID)
	}
	if len(a.notices) == 0 {
		t.Fatalf("expected undo toast notice to be queued")
	}
	n := a.notices[len(a.notices)-1]
	if n.action == "" || n.onAction == nil {
		t.Fatalf("expected undo action on notice, got %+v", n)
	}

	n.onAction()
	if chatArchived(c2) {
		t.Fatalf("expected undo to unarchive c2")
	}
	if a.activeChatID != "c2" {
		t.Fatalf("expected undo to re-select previously active c2, got %q", a.activeChatID)
	}
}

func TestRestoreArchivedChatEmitsUndoToastAndReArchives(t *testing.T) {
	a := New("")
	c := &chatState{meta: Chat{ID: "c1", Title: "Alpha", ArchivedAt: time.Now().UnixMilli()}}
	a.chats = []*chatState{c}

	a.restoreArchivedChat(c)
	if chatArchived(c) {
		t.Fatalf("expected c to be restored")
	}
	if len(a.notices) == 0 {
		t.Fatalf("expected undo toast notice after restore")
	}
	n := a.notices[len(a.notices)-1]
	if n.onAction == nil {
		t.Fatalf("expected undo callback")
	}
	n.onAction()
	if !chatArchived(c) {
		t.Fatalf("expected undo after restore to re-archive c")
	}
}

func TestCloseAndReopenWorkbenchTab(t *testing.T) {
	a := New("")
	c1 := &chatState{meta: Chat{ID: "c1", Title: "One"}}
	c2 := &chatState{meta: Chat{ID: "c2", Title: "Two"}}
	a.chats = []*chatState{c1, c2}
	a.workbenchTabs = []workbenchTab{
		{kind: workbenchTabChat, page: pageChat, chatID: "c1"},
		{kind: workbenchTabChat, page: pageChat, chatID: "c2"},
	}
	a.workbenchActiveTab = 1

	a.closeActiveWorkbenchTab()
	if len(a.workbenchTabs) != 1 || len(a.closedWorkbenchTabs) != 1 {
		t.Fatalf("expected 1 open tab and 1 closed tab, got %d / %d", len(a.workbenchTabs), len(a.closedWorkbenchTabs))
	}

	a.reopenClosedWorkbenchTab()
	if len(a.workbenchTabs) != 2 {
		t.Fatalf("expected 2 open tabs after reopen, got %d", len(a.workbenchTabs))
	}
	if a.workbenchActiveTab != 1 || a.workbenchTabs[1].chatID != "c2" {
		t.Fatalf("expected reopened tab c2 to be active at index 1, got idx=%d tab=%+v", a.workbenchActiveTab, a.workbenchTabs[1])
	}
}

func TestCommandPaletteContextAwareAndFiltering(t *testing.T) {
	a := New("")
	c := &chatState{meta: Chat{ID: "c1", Title: "Release Notes"}}
	a.chats = []*chatState{c}
	a.activeChatID = "c1"

	a.openCommandPalette()
	if !a.commandPalette.open {
		t.Fatalf("expected command palette to be open")
	}

	items := a.commandPaletteItems()
	hasArchive := false
	hasReopen := false
	for _, it := range items {
		if it.id == "cmd:archive-chat" {
			hasArchive = true
		}
		if it.id == "cmd:reopen-tab" {
			hasReopen = true
		}
	}
	if !hasArchive {
		t.Fatalf("expected cmd:archive-chat when active chat is archivable")
	}
	if hasReopen {
		t.Fatalf("did not expect cmd:reopen-tab when no tabs have been closed")
	}

	a.commandPalette.query = "Release Notes"
	filtered := a.commandPaletteItems()
	var jumpItem *commandPaletteItem
	for i := range filtered {
		if filtered[i].id == "cmd:new-chat" {
			t.Fatalf("did not expect cmd:new-chat to match %q", a.commandPalette.query)
		}
		if filtered[i].id == "chat:c1" {
			jumpItem = &filtered[i]
		}
	}
	if jumpItem == nil {
		t.Fatalf("expected chat:c1 in filtered results, got %+v", filtered)
	}

	a.executeCommandPaletteItem(*jumpItem)
	if a.commandPalette.open {
		t.Fatalf("expected executing item to close command palette")
	}
}
