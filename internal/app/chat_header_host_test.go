package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
	jui "jijm/internal/ui"
)

// A chat header must say which host the session runs on: opening a chat
// on this device does not move the agent here, and a remote chat must
// not be indistinguishable from a local one.
func TestChatHeaderShowsHostLabel(t *testing.T) {
	a, _, _ := composerFixture(t)
	chat := a.active()

	tt := ui.NewTester(a.chatHeader, float32(900), float32(jui.ChatHeaderHeight))
	tt.Frame()
	if _, ok := tt.Find("chat header host Local"); !ok {
		t.Fatalf("local chat header shows no host label: %q", tt.Texts())
	}

	chat.meta.HostID = "wsl-host"
	chat.meta.Host = "WSL box"
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("chat header host WSL box"); !ok {
		t.Fatalf("remote chat header does not name its host: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat header host Local"); ok {
		t.Fatalf("remote chat header still claims to run locally: %q", tt.Texts())
	}
}

// In desk mode the chat pane has no header row, so the sidebar row is
// where a remote chat must be told apart from a local one.
func TestChatRowShowsRemoteHostLabel(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "Remote chat", "Local chat")
	chats[0].meta.HostID = "wsl-host"
	chats[0].meta.Host = "WSL box"

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	if _, ok := tt.Find("chat row host " + chats[0].meta.ID + " WSL box"); !ok {
		t.Fatalf("remote chat row does not name its host: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat row host " + chats[1].meta.ID + " Local"); ok {
		t.Fatalf("local chat row carries a host label: %q", tt.Texts())
	}
}

func TestChatTerminalDockShowsHostLabel(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "Chat A")
	a.selectChat(chats[0].meta.ID)
	chats[0].meta.HostID = "wsl-host"
	chats[0].meta.Host = "WSL box"

	b := a.chatTerminalBucketFor(chats[0].meta.ID)
	b.open = true
	b.items = []host.ChatTerminalInfo{
		{Address: "t1", ChatID: chats[0].meta.ID, Name: "Terminal 1", Status: "running", Cwd: "/home/user/work"},
	}
	b.active = "t1"

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	if _, ok := tt.Find("chat terminal host WSL box"); !ok {
		t.Fatalf("terminal dock does not name its host: %q", tt.Texts())
	}
}
