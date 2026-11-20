package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/host"
	"jijm/internal/remote"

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

// previewDialTransport answers every tunnel open by dialing target with the
// caller's context; err, when set, fails the open instead.
type previewDialTransport struct {
	target string
	err    error

	mu    sync.Mutex
	opens []previewTunnelOpen
}

type previewTunnelOpen struct {
	host string
	port int
}

func (t *previewDialTransport) OpenClient(context.Context, remote.ClientConfig) (*remote.Client, error) {
	return nil, errors.New("previewDialTransport: OpenClient not used")
}

func (t *previewDialTransport) Close() error { return nil }

func (t *previewDialTransport) OpenTunnel(ctx context.Context, _ remote.ClientConfig, host string, port int) (remote.StreamConn, error) {
	t.mu.Lock()
	t.opens = append(t.opens, previewTunnelOpen{host: host, port: port})
	err := t.err
	t.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", t.target)
}

func (t *previewDialTransport) recorded() []previewTunnelOpen {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]previewTunnelOpen(nil), t.opens...)
}

// previewTunnelApp is an app whose paired host opens tunnels through
// transport. Every listener it binds is closed at test end.
func previewTunnelApp(t *testing.T, transport *previewDialTransport) (*App, string) {
	t.Helper()
	mgr := newRemoteHostTestManager(t, nil, nil, remoteHostManagerConfig{})
	rec := testRemoteHostRecord(chatPreviewHostID, "workspace")
	if err := mgr.registry.upsert(rec); err != nil {
		t.Fatalf("register host: %v", err)
	}
	w := newTestRemoteHostWorker(mgr, rec)
	w.setConnected(true)
	registerTestRemoteHost(mgr, w)
	mgr.cfg.transport = func(context.Context, remoteHostRecord) (remote.Transport, error) {
		return transport, nil
	}
	a := New("")
	a.remoteHosts = mgr
	t.Cleanup(a.closePreviewTunnels)
	return a, rec.HostID
}

func previewTunnelResponse(t *testing.T, port int, path string) (int, string, string) {
	t.Helper()
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := client.Get("http://127.0.0.1:" + strconv.Itoa(port) + path)
	if err != nil {
		t.Fatalf("GET through tunnel: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read tunnel response: %v", err)
	}
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(body)
}

func TestPreviewTunnelProxiesHTTP(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "upstream %s", r.URL.Path)
	}))
	defer upstream.Close()
	transport := &previewDialTransport{target: strings.TrimPrefix(upstream.URL, "http://")}
	a, hostID := previewTunnelApp(t, transport)

	tun, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab01", previewTarget{host: "127.0.0.1", port: 5173})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	status, _, body := previewTunnelResponse(t, tun.localPort, "/hello")
	if status != http.StatusOK || body != "upstream /hello" {
		t.Fatalf("response = %d %q, want 200 %q", status, body, "upstream /hello")
	}
	opens := transport.recorded()
	if len(opens) != 1 || opens[0].host != "127.0.0.1" || opens[0].port != 5173 {
		t.Fatalf("opens = %+v, want one 127.0.0.1:5173", opens)
	}
}

func TestPreviewTunnelReusesListener(t *testing.T) {
	a, hostID := previewTunnelApp(t, &previewDialTransport{target: "127.0.0.1:1"})
	first, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab01", previewTarget{host: "127.0.0.1", port: 5173})
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	second, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat02", "tab02", previewTarget{host: "127.0.0.1", port: 5173})
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	if first != second || first.localPort != second.localPort {
		t.Fatalf("same host and port bound %v and %v, want one listener", first.localPort, second.localPort)
	}
	if len(first.refs) != 2 {
		t.Fatalf("refs = %v, want two tabs", first.refs)
	}

	// Another remote port is its own listener.
	other, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab01", previewTarget{host: "127.0.0.1", port: 8080})
	if err != nil {
		t.Fatalf("other port acquire: %v", err)
	}
	if other == first {
		t.Fatal("two remote ports shared one listener")
	}
}

func TestPreviewTunnelReleasesWhenRefsEmpty(t *testing.T) {
	a, hostID := previewTunnelApp(t, &previewDialTransport{target: "127.0.0.1:1"})
	tun, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab01", previewTarget{host: "127.0.0.1", port: 5173})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab02", previewTarget{host: "127.0.0.1", port: 5173}); err != nil {
		t.Fatalf("second tab acquire: %v", err)
	}

	a.releasePreviewTunnel("chat01", "tab01")
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(tun.localPort), time.Second)
	if err != nil {
		t.Fatalf("the listener closed while a tab still used it: %v", err)
	}
	conn.Close()

	a.releasePreviewTunnel("chat01", "tab02")
	conn, err = net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(tun.localPort), time.Second)
	if err == nil {
		conn.Close()
		t.Fatal("the listener stayed open after its last tab closed")
	}
	again, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab01", previewTarget{host: "127.0.0.1", port: 5173})
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	if again == tun {
		t.Fatal("a released tunnel was handed out again")
	}
}

func TestPreviewTunnelBadGateway(t *testing.T) {
	transport := &previewDialTransport{err: errors.New("connection refused")}
	a, hostID := previewTunnelApp(t, transport)
	tun, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab01", previewTarget{host: "127.0.0.1", port: 5173})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	status, contentType, body := previewTunnelResponse(t, tun.localPort, "/")
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", status)
	}
	if !strings.Contains(contentType, "text/html") {
		t.Fatalf("content type = %q, want HTML", contentType)
	}
	for _, want := range []string{"workspace", "connection refused", "无法打开远程预览", "确认 host 在线且端口仍在监听"} {
		if !strings.Contains(body, want) {
			t.Fatalf("502 page lacks %q: %s", want, body)
		}
	}
}

func TestPreviewTunnelFallsBackWhenPortBusy(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy a port: %v", err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port

	a, hostID := previewTunnelApp(t, &previewDialTransport{target: "127.0.0.1:1"})
	tun, err := a.acquirePreviewTunnel(context.Background(), hostID, "chat01", "tab01", previewTarget{host: "127.0.0.1", port: port})
	if err != nil {
		t.Fatalf("acquire on a busy port: %v", err)
	}
	if tun.localPort == port {
		t.Fatalf("bound the busy port %d", port)
	}
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(tun.localPort), time.Second)
	if err != nil {
		t.Fatalf("fallback listener refuses connections: %v", err)
	}
	conn.Close()
}

// previewOpenApp is ready to open remote previews: one remote chat on a
// connected, tunnel-capable host, a fake Browser pane and a posted-work
// queue.
func previewOpenApp(t *testing.T, transport *previewDialTransport) (*App, *chatState, *fakeBrowserPane, chan func()) {
	t.Helper()
	a, hostID := previewTunnelApp(t, transport)
	chat := a.active()
	chat.meta.HostID = hostID
	chat.meta.Host = "workspace"
	link := &remoteChatLink{app: a, chatID: chat.meta.ID, state: remoteChatOnline}
	link.hostHello.Store(true)
	link.hostAPI.Store(int64(host.HostAPIVersion))
	a.remoteChats = map[string]*remoteChatLink{hostID: link}
	pane := &fakeBrowserPane{}
	a.browser.newPane = func() (browserPane, error) { return pane, nil }
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	return a, chat, pane, posted
}

func TestOpenRemotePreviewOpensLocalBrowserTab(t *testing.T) {
	a, chat, pane, posted := previewOpenApp(t, &previewDialTransport{target: "127.0.0.1:1"})
	a.openRemotePreview(chat.meta.ID, "http://localhost:5173/app?q=1")
	nextPost(t, posted)

	if a.inspector.tab != inspectorBrowser {
		t.Fatalf("inspector tab = %v, want Browser", a.inspector.tab)
	}
	tab := a.browserActiveTabFor(chat.meta.ID)
	if tab == nil || tab.previewKey == "" {
		t.Fatalf("tab %+v has no preview key", tab)
	}
	loaded := pane.loadedURLs()
	if len(loaded) != 1 {
		t.Fatalf("loaded %q, want one URL", loaded)
	}
	parsed, err := url.Parse(loaded[0])
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" {
		t.Fatalf("loaded %q, want http://127.0.0.1:<port>", loaded[0])
	}
	if parsed.Path != "/app" || parsed.RawQuery != "q=1" {
		t.Fatalf("loaded %q lost path or query", loaded[0])
	}
	if parsed.Port() == "" {
		t.Fatalf("loaded %q has no local port", loaded[0])
	}
	if a.browser.address != loaded[0] {
		t.Fatalf("address bar = %q, want %q", a.browser.address, loaded[0])
	}

	// The page committing its URL is what fills tab.url.
	pane.didNavigate(loaded[0])
	nextPost(t, posted)
	if tab.url != loaded[0] {
		t.Fatalf("tab url = %q, want %q", tab.url, loaded[0])
	}

	// Closing the tab releases the listener.
	a.closeBrowserTabFor(chat.meta.ID, tab)
	conn, err := net.DialTimeout("tcp", parsed.Host, time.Second)
	if err == nil {
		conn.Close()
		t.Fatal("the listener stayed open after its tab closed")
	}
}

func TestStopClosesPreviewTunnels(t *testing.T) {
	// No host manager: Stop waits for its workers, and this test only owns
	// the listener lifecycle.
	a := New("")
	t.Cleanup(a.closePreviewTunnels)
	tun, err := a.acquirePreviewTunnel(context.Background(), "host01", "chat01", "tab01", previewTarget{host: "127.0.0.1", port: 5173})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	a.Stop()
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(tun.localPort), time.Second)
	if err == nil {
		conn.Close()
		t.Fatal("App.Stop left a preview listener open")
	}
}
