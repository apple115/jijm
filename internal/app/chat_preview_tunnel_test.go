package app

import (
	"slices"
	"testing"

	"jijm/internal/host"

	"github.com/egoist/mygo/ui"
)

const chatPreviewHostID = "a1b2c3d4e5f60718"

// chatPreviewFixture is a window with one remote chat whose host is paired,
// connected, and has announced the tunnel capability. Subtests take one
// condition away at a time.
func chatPreviewFixture(t *testing.T) (*App, *chatState, *remoteHostWorker, *remoteChatLink) {
	t.Helper()
	mgr := newRemoteHostTestManager(t, nil, nil, remoteHostManagerConfig{})
	rec := testRemoteHostRecord(chatPreviewHostID, "workspace")
	if err := mgr.registry.upsert(rec); err != nil {
		t.Fatalf("register host: %v", err)
	}
	w := newTestRemoteHostWorker(mgr, rec)
	w.setConnected(true)
	registerTestRemoteHost(mgr, w)
	a := New("")
	a.remoteHosts = mgr
	chat := a.active()
	chat.meta.HostID = rec.HostID
	chat.meta.Host = rec.Name
	link := &remoteChatLink{app: a, record: rec, chatID: chat.meta.ID, state: remoteChatOnline}
	link.hostHello.Store(true)
	link.hostAPI.Store(int64(host.HostAPIVersion))
	a.remoteChats = map[string]*remoteChatLink{rec.HostID: link}
	return a, chat, w, link
}

func TestChatPreviewTarget(t *testing.T) {
	t.Run("loopback URLs", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			raw  string
			host string
			port int
		}{
			{"localhost", "http://localhost:5173/x", "localhost", 5173},
			{"v4", "http://127.0.0.1:8080/", "127.0.0.1", 8080},
			{"v6", "http://[::1]:3000/", "::1", 3000},
			{"any address", "http://0.0.0.0:5173/", "127.0.0.1", 5173},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, chat, _, _ := chatPreviewFixture(t)
				target, ok := a.chatPreviewTarget(chat.meta.ID, tc.raw)
				if !ok || target.host != tc.host || target.port != tc.port {
					t.Fatalf("chatPreviewTarget(%q) = %+v, %v; want %s:%d", tc.raw, target, ok, tc.host, tc.port)
				}
			})
		}
	})

	t.Run("other URLs", func(t *testing.T) {
		for _, raw := range []string{
			"https://localhost:5173/x",
			"mailto:someone@example.com",
			"http://example.com:5173/",
			"http://localhost/",
			"http://localhost:443/",
			"http://localhost:22/",
			"http://localhost:0/",
			"http://localhost:70000/",
			"not a url",
		} {
			t.Run(raw, func(t *testing.T) {
				a, chat, _, _ := chatPreviewFixture(t)
				if target, ok := a.chatPreviewTarget(chat.meta.ID, raw); ok {
					t.Fatalf("chatPreviewTarget(%q) = %+v, want no target", raw, target)
				}
				if label, ok := a.chatPreviewOpenLabel(chat.meta.ID, raw); ok {
					t.Fatalf("chatPreviewOpenLabel(%q) = %q, want none", raw, label)
				}
			})
		}
	})

	const raw = "http://localhost:5173/x"
	t.Run("local chat", func(t *testing.T) {
		a, chat, _, _ := chatPreviewFixture(t)
		chat.meta.HostID = ""
		if target, ok := a.chatPreviewTarget(chat.meta.ID, raw); ok {
			t.Fatalf("local chat previewed %+v", target)
		}
	})
	t.Run("host offline", func(t *testing.T) {
		a, chat, w, _ := chatPreviewFixture(t)
		w.setConnected(false)
		if target, ok := a.chatPreviewTarget(chat.meta.ID, raw); ok {
			t.Fatalf("offline host previewed %+v", target)
		}
	})
	t.Run("hello not seen", func(t *testing.T) {
		a, chat, _, link := chatPreviewFixture(t)
		link.hostHello.Store(false)
		if target, ok := a.chatPreviewTarget(chat.meta.ID, raw); ok {
			t.Fatalf("host without hello previewed %+v", target)
		}
	})
	t.Run("old host", func(t *testing.T) {
		a, chat, _, link := chatPreviewFixture(t)
		link.hostAPI.Store(int64(host.HostTunnelAPIVersion - 1))
		if target, ok := a.chatPreviewTarget(chat.meta.ID, raw); ok {
			t.Fatalf("old host previewed %+v", target)
		}
	})
	t.Run("unknown chat", func(t *testing.T) {
		a, _, _, _ := chatPreviewFixture(t)
		if target, ok := a.chatPreviewTarget("missing", raw); ok {
			t.Fatalf("unknown chat previewed %+v", target)
		}
	})
}

func TestChatPreviewMenuItems(t *testing.T) {
	const linkText = "预览"
	const raw = "http://localhost:5173/x"

	bodyMenu := func(t *testing.T, a *App, chat *chatState) []string {
		t.Helper()
		tt := ui.NewTester(func(c *ui.Context) {
			a.chatMarkdownForItem(c, "打开 ["+linkText+"]("+raw+") 看看", a.chatFileOriginFor(chat), "")
		}, 900, 400)
		tt.Frame()
		if err := tt.RightClick(linkText); err != nil {
			t.Fatalf("right click link: %v", err)
		}
		return tt.Menu()
	}

	t.Run("remote body link", func(t *testing.T) {
		a, chat, _, _ := chatPreviewFixture(t)
		got := bodyMenu(t, a, chat)
		want := []string{"通过 workspace 打开", "-", "复制链接"}
		if !slices.Equal(got, want) {
			t.Fatalf("menu = %q, want %q", got, want)
		}
	})

	t.Run("local body link keeps copy", func(t *testing.T) {
		a, chat, _, _ := chatPreviewFixture(t)
		chat.meta.HostID = ""
		got := bodyMenu(t, a, chat)
		want := []string{"复制链接"}
		if !slices.Equal(got, want) {
			t.Fatalf("menu = %q, want %q", got, want)
		}
	})

	t.Run("offline host body link keeps copy", func(t *testing.T) {
		a, chat, w, _ := chatPreviewFixture(t)
		w.setConnected(false)
		got := bodyMenu(t, a, chat)
		want := []string{"复制链接"}
		if !slices.Equal(got, want) {
			t.Fatalf("menu = %q, want %q", got, want)
		}
	})

	chipMenu := func(t *testing.T, a *App, chatID string) []string {
		t.Helper()
		item := ChatItem{
			ID:         "as:1",
			Kind:       ChatAssistant,
			Text:       "see `" + raw + "`",
			FileOrigin: chatFileOrigin{chatID: chatID},
		}
		tt := ui.NewTester(func(c *ui.Context) { a.assistantLinkRows(c, item) }, 900, 200)
		tt.Frame()
		if err := tt.RightClick("chat link " + raw); err != nil {
			t.Fatalf("right click chip: %v", err)
		}
		return tt.Menu()
	}

	t.Run("remote link chip", func(t *testing.T) {
		a, chat, _, _ := chatPreviewFixture(t)
		got := chipMenu(t, a, chat.meta.ID)
		want := []string{"通过 workspace 打开", "在浏览器打开", "复制链接"}
		if !slices.Equal(got, want) {
			t.Fatalf("menu = %q, want %q", got, want)
		}
	})

	t.Run("local link chip keeps browser and copy", func(t *testing.T) {
		a, chat, _, _ := chatPreviewFixture(t)
		chat.meta.HostID = ""
		got := chipMenu(t, a, chat.meta.ID)
		want := []string{"在浏览器打开", "复制链接"}
		if !slices.Equal(got, want) {
			t.Fatalf("menu = %q, want %q", got, want)
		}
	})
}
