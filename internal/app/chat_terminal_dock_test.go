package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
)

func TestChatTerminalDockRendersTabsAndIsolatesPerChat(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "Chat A", "Chat B")
	a.selectChat(chats[0].meta.ID)

	bA := a.chatTerminalBucketFor(chats[0].meta.ID)
	bA.open = true
	bA.items = []host.ChatTerminalInfo{
		{Address: "t1", ChatID: chats[0].meta.ID, Name: "Terminal 1", Status: "running", Cwd: "/code/a"},
		{Address: "t2", ChatID: chats[0].meta.ID, Name: "Terminal 2", Status: "running", Cwd: "/code/a"},
	}
	bA.active = "t1"

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()

	if _, ok := tt.Find("chat terminal toggle"); !ok {
		t.Fatalf("missing chat terminal toggle button: %q", tt.Texts())
	}
	pane, ok := tt.Find("chat pane")
	if !ok {
		t.Fatalf("missing chat pane: %q", tt.Texts())
	}
	dockEl, ok := tt.Find("chat terminal dock")
	if !ok {
		t.Fatalf("missing chat terminal dock: %q", tt.Texts())
	}
	if dockEl.W != pane.W {
		t.Fatalf("dock width = %.1f, want full chat pane width %.1f", dockEl.W, pane.W)
	}
	if _, ok := tt.Find("terminal tab Terminal 1"); !ok {
		t.Fatalf("missing Terminal 1 tab: %q", tt.Texts())
	}
	if _, ok := tt.Find("terminal tab Terminal 2"); !ok {
		t.Fatalf("missing Terminal 2 tab: %q", tt.Texts())
	}

	// Switch to Chat B: dock hides because Chat B's dock is closed.
	a.selectChat(chats[1].meta.ID)
	tt.Frame()
	if _, ok := tt.Find("chat terminal dock"); ok {
		t.Fatalf("Chat A's dock leaked into Chat B: %q", tt.Texts())
	}

	// Switch back to Chat A: dock reappears with its tabs.
	a.selectChat(chats[0].meta.ID)
	tt.Frame()
	if _, ok := tt.Find("terminal tab Terminal 1"); !ok {
		t.Fatalf("Chat A's dock did not reappear: %q", tt.Texts())
	}

	// Close one tab -> other tab remains active.
	a.closeChatTerminal("t1")
	tt.Frame()
	if bA.active != "t2" || len(bA.items) != 1 || !bA.open {
		t.Fatalf("after closing t1: open=%v active=%q items=%+v", bA.open, bA.active, bA.items)
	}

	// Close last tab -> dock automatically collapses.
	a.closeChatTerminal("t2")
	tt.Frame()
	if bA.open || len(bA.items) != 0 {
		t.Fatalf("after closing last tab: open=%v items=%+v", bA.open, bA.items)
	}
	if _, ok := tt.Find("chat terminal dock"); ok {
		t.Fatalf("dock stayed visible after last terminal closed")
	}
}

func TestChatTerminalDockClearsOnArchive(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "Chat A", "Chat B")
	a.selectChat(chats[0].meta.ID)

	b := a.chatTerminalBucketFor(chats[0].meta.ID)
	b.open = true
	b.items = []host.ChatTerminalInfo{{Address: "t1", ChatID: chats[0].meta.ID, Name: "Terminal 1", Status: "running"}}
	b.active = "t1"

	a.archiveChatFromSidebar(chats[0])
	if a.chatTerm.byChat[chats[0].meta.ID] != nil {
		t.Fatalf("archived chat kept its terminal bucket: %+v", a.chatTerm.byChat[chats[0].meta.ID])
	}
}

func TestChatTerminalDockCollapsesAnimated(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "Chat A")
	a.selectChat(chats[0].meta.ID)

	b := a.chatTerminalBucketFor(chats[0].meta.ID)
	b.open = true
	b.items = []host.ChatTerminalInfo{{Address: "t1", ChatID: chats[0].meta.ID, Name: "Terminal 1", Status: "running"}}
	b.active = "t1"

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	toggle, ok := tt.Find("chat terminal toggle")
	if !ok {
		t.Fatalf("missing chat terminal toggle button: %q", tt.Texts())
	}
	if err := tt.Click("chat terminal toggle"); err != nil {
		t.Fatalf("click chat terminal toggle: %v", err)
	}
	tt.Frame()
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	mid, ok := tt.Find("chat terminal toggle")
	if !ok {
		t.Fatalf("toggle disappeared mid-collapse: %q", tt.Texts())
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	end, ok := tt.Find("chat terminal toggle")
	if !ok {
		t.Fatalf("toggle disappeared after collapse: %q", tt.Texts())
	}
	if !(mid.Y > toggle.Y && end.Y > mid.Y) {
		t.Fatalf("dock did not collapse gradually: toggle Y open=%.1f mid=%.1f end=%.1f", toggle.Y, mid.Y, end.Y)
	}
}
