package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/host"
	"jijm/internal/remote"
)

type previewOpenCall struct {
	hostID string
	host   string
	port   int
}

type fakePreviewOpener struct {
	mu    sync.Mutex
	calls []previewOpenCall
	open  func(previewOpenCall) (remote.StreamConn, error)
}

func (f *fakePreviewOpener) openTunnel(_ context.Context, hostID, host string, port int) (remote.StreamConn, error) {
	f.mu.Lock()
	call := previewOpenCall{hostID: hostID, host: host, port: port}
	f.calls = append(f.calls, call)
	open := f.open
	f.mu.Unlock()
	if open == nil {
		return nil, errors.New("test: no tunnel configured")
	}
	return open(call)
}

func (f *fakePreviewOpener) opened() []previewOpenCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]previewOpenCall(nil), f.calls...)
}

func TestChatPreviewURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want previewTarget
		ok   bool
	}{
		{"localhost with path and query", "http://localhost:5173/app?x=1", previewTarget{host: "localhost", port: 5173}, true},
		{"loopback address", "http://127.0.0.1:3000", previewTarget{host: "127.0.0.1", port: 3000}, true},
		{"wildcard becomes loopback", "http://0.0.0.0:8080/", previewTarget{host: "127.0.0.1", port: 8080}, true},
		{"ipv6 loopback", "http://[::1]:9000/", previewTarget{host: "::1", port: 9000}, true},
		{"host case is ignored", "http://LOCALHOST:5200/", previewTarget{host: "localhost", port: 5200}, true},
		{"lowest allowed port", "http://localhost:1024/", previewTarget{host: "localhost", port: 1024}, true},
		{"highest allowed port", "http://localhost:65535/", previewTarget{host: "localhost", port: 65535}, true},
		{"https is not a tunnel", "https://localhost:5173/", previewTarget{}, false},
		{"default http port is too low", "http://localhost/", previewTarget{}, false},
		{"privileged port is refused", "http://localhost:80/", previewTarget{}, false},
		{"port above the range", "http://localhost:70000/", previewTarget{}, false},
		{"non-loopback host", "http://example.com:5173/", previewTarget{}, false},
		{"non-numeric port", "http://localhost:abc/", previewTarget{}, false},
		{"relative path", "/relative", previewTarget{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := chatPreviewURL(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("chatPreviewURL(%q) = %+v, %v; want %+v, %v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestPreviewURLProblem(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"supported link", "http://localhost:5173/", ""},
		{"non-loopback link", "http://example.com:5173/", ""},
		{"unparseable link", "http://[::1", ""},
		{"https loopback", "https://localhost:5173/", "预览隧道只支持 http:// 链接"},
		{"default port", "http://localhost/", "预览隧道只支持 1024–65535 端口"},
		{"privileged port", "http://127.0.0.1:443/", "预览隧道只支持 1024–65535 端口"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := previewURLProblem(tc.in); got != tc.want {
				t.Fatalf("previewURLProblem(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestPreviewTunnelRefusal(t *testing.T) {
	cases := []struct {
		name  string
		state previewHostState
		want  string
	}{
		{
			name:  "unpaired",
			state: previewHostState{name: "workspace"},
			want:  "尚未与远端 host workspace 配对",
		},
		{
			name:  "disconnected",
			state: previewHostState{name: "workspace", paired: true},
			want:  "远端 host workspace 当前未连接，无法打开预览隧道",
		},
		{
			name:  "still handshaking",
			state: previewHostState{name: "workspace", paired: true, connected: true},
			want:  "正在连接远端 host workspace，请稍后再试",
		},
		{
			name:  "host without the capability",
			state: previewHostState{name: "workspace", paired: true, connected: true, helloSeen: true},
			want:  "远端 host workspace 不支持预览隧道，请升级 host",
		},
		{
			name:  "ready",
			state: previewHostState{name: "workspace", paired: true, connected: true, helloSeen: true, hasTunnel: true},
			want:  "",
		},
		{
			name:  "unnamed host",
			state: previewHostState{},
			want:  "尚未与远端 host 远程主机 配对",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := previewTunnelRefusal(tc.state); got != tc.want {
				t.Fatalf("previewTunnelRefusal(%+v) = %q, want %q", tc.state, got, tc.want)
			}
		})
	}
}

func TestPreviewBadGatewayPageEscapesText(t *testing.T) {
	page := string(remote.PreviewBadGatewayPage("<b>host</b>", "a<b & c"))
	if strings.Contains(page, "<b>host</b>") {
		t.Fatalf("page kept raw host markup: %s", page)
	}
	if !strings.Contains(page, "&lt;b&gt;host&lt;/b&gt;") {
		t.Fatalf("page does not escape the host: %s", page)
	}
	if !strings.Contains(page, "a&lt;b &amp; c") {
		t.Fatalf("page does not escape the reason: %s", page)
	}
}

func TestChatPreviewLabelOnlyForRemoteLoopbackLinks(t *testing.T) {
	a := &App{chats: []*chatState{
		{meta: Chat{ID: "aaaaaaaaaaaaaaaa"}},
		{meta: Chat{ID: "bbbbbbbbbbbbbbbb", HostID: "0123456789abcdef"}},
	}}

	if _, ok := a.chatPreviewLabel("aaaaaaaaaaaaaaaa", "http://localhost:5173/"); ok {
		t.Fatal("local chat offered a preview tunnel")
	}
	if _, ok := a.chatPreviewLabel("bbbbbbbbbbbbbbbb", "https://localhost:5173/"); ok {
		t.Fatal("https link offered a preview tunnel")
	}
	if _, ok := a.chatPreviewLabel("bbbbbbbbbbbbbbbb", "http://example.com/"); ok {
		t.Fatal("non-loopback link offered a preview tunnel")
	}
	if _, ok := a.chatPreviewLabel("cccccccccccccccc", "http://localhost:5173/"); ok {
		t.Fatal("unknown chat offered a preview tunnel")
	}
	label, ok := a.chatPreviewLabel("bbbbbbbbbbbbbbbb", "http://localhost:5173/")
	if !ok || label != "通过 0123456789abcdef 打开" {
		t.Fatalf("label = %q, %v; want 通过 0123456789abcdef 打开, true", label, ok)
	}
}

func TestChatLinkTunnelExplainsWhyItDidNotTunnel(t *testing.T) {
	a := &App{chats: []*chatState{
		{meta: Chat{ID: "aaaaaaaaaaaaaaaa"}},
		{meta: Chat{ID: "bbbbbbbbbbbbbbbb", HostID: "0123456789abcdef"}},
	}}

	if a.chatLinkTunnel("aaaaaaaaaaaaaaaa", "http://localhost:5173/") {
		t.Fatal("local chat handled a loopback link as a tunnel")
	}
	if len(a.notices) != 0 {
		t.Fatalf("local chat produced notices: %+v", a.notices)
	}

	if !a.chatLinkTunnel("bbbbbbbbbbbbbbbb", "http://localhost:5173/") {
		t.Fatal("remote chat did not handle its loopback link")
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "配对") {
		t.Fatalf("notices = %+v, want one pairing refusal", a.notices)
	}

	a.notices = nil
	if !a.chatLinkTunnel("bbbbbbbbbbbbbbbb", "https://localhost:5173/") {
		t.Fatal("remote chat did not handle its https loopback link")
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "只支持 http://") {
		t.Fatalf("notices = %+v, want one scheme refusal", a.notices)
	}

	a.notices = nil
	if a.chatLinkTunnel("bbbbbbbbbbbbbbbb", "https://example.com/") {
		t.Fatal("remote chat claimed a non-loopback link")
	}
	if len(a.notices) != 0 {
		t.Fatalf("non-loopback link produced notices: %+v", a.notices)
	}
}

func TestOpenRemotePreviewForwardsThroughTheTunnel(t *testing.T) {
	a := &App{}
	t.Cleanup(a.closePreviewTunnels)

	seen := make(chan string, 1)
	opener := &fakePreviewOpener{open: func(previewOpenCall) (remote.StreamConn, error) {
		server, client := net.Pipe()
		go func() {
			defer server.Close()
			req, err := http.ReadRequest(bufio.NewReader(server))
			if err != nil {
				return
			}
			body := req.Host + " " + req.URL.Path + " " + req.Header.Get("Origin")
			seen <- body
			_, _ = fmt.Fprintf(server, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		}()
		return client, nil
	}}

	opened := make(chan string, 1)
	originalOpenLocalPath := openLocalPath
	openLocalPath = func(path string) error {
		opened <- path
		return nil
	}
	t.Cleanup(func() { openLocalPath = originalOpenLocalPath })

	a.openRemotePreviewWith(opener, "0123456789abcdef", "workspace", "http://localhost:5173/app?x=1", previewTarget{host: "localhost", port: 5173})

	var localURL string
	select {
	case localURL = <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the preview URL")
	}
	u, err := url.Parse(localURL)
	if err != nil {
		t.Fatalf("parse opened URL %q: %v", localURL, err)
	}
	if u.Hostname() != "127.0.0.1" {
		t.Fatalf("opened host = %q, want 127.0.0.1", u.Hostname())
	}
	if u.Path != "/app" || u.RawQuery != "x=1" {
		t.Fatalf("opened URL lost its request: %q", localURL)
	}

	// The app keeps its own authority even though the browser reached a
	// different local port: hosts that validate the authority would refuse it.
	req, err := http.NewRequest(http.MethodGet, localURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "http://"+u.Host)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("request through preview: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %s", resp.Status)
	}
	if got, want := string(body), "localhost:5173 /app http://localhost:5173"; got != want {
		t.Fatalf("upstream saw %q, want %q", got, want)
	}

	calls := opener.opened()
	if len(calls) == 0 || calls[0] != (previewOpenCall{hostID: "0123456789abcdef", host: "localhost", port: 5173}) {
		t.Fatalf("opener calls = %+v, want a localhost:5173 call", calls)
	}
}

// TestPreviewMirrorPrefersALocalOrigin pins the routing rule: a directly
// reachable host is served from this client's loopback; a relay-only or older
// host keeps the host-side proxy.
func TestPreviewMirrorPrefersALocalOrigin(t *testing.T) {
	tunnelCaller := &fakePreviewProxyCaller{caps: host.Caps{Version: host.HostTunnelAPIVersion}}
	oldCaller := &fakePreviewProxyCaller{caps: host.Caps{Version: host.HostTunnelAPIVersion - 1}}
	opener := &fakePreviewOpener{}
	for _, tc := range []struct {
		name   string
		caller previewProxyCaller
		opener previewTunnelOpener
		direct bool
		want   bool
	}{
		{"direct host with tunnels", tunnelCaller, opener, true, true},
		{"direct host without a tunnel API", oldCaller, opener, true, false},
		{"relay-only host", tunnelCaller, opener, false, false},
		{"no tunnel opener", tunnelCaller, nil, true, false},
		{"no chat link", nil, opener, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := previewMirrorReady(tc.caller, tc.opener, tc.direct); got != tc.want {
				t.Fatalf("previewMirrorReady = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAcquirePreviewTunnelReusesOneListenerPerTarget(t *testing.T) {
	a := &App{}
	t.Cleanup(a.closePreviewTunnels)
	opener := &fakePreviewOpener{}
	target := previewTarget{host: "localhost", port: 45913}

	first, err := a.acquirePreviewTunnel(t.Context(), opener, "0123456789abcdef", "workspace", target)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	second, err := a.acquirePreviewTunnel(t.Context(), opener, "0123456789abcdef", "workspace", target)
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	if first != second {
		t.Fatalf("same target produced two tunnels: %p and %p", first, second)
	}

	other, err := a.acquirePreviewTunnel(t.Context(), opener, "0123456789abcdef", "workspace", previewTarget{host: "localhost", port: 45914})
	if err != nil {
		t.Fatalf("other acquire: %v", err)
	}
	if other == first {
		t.Fatal("a different port reused the first tunnel")
	}
}

func TestPreviewTunnelAnswersBadGatewayWhenTheStreamFails(t *testing.T) {
	a := &App{}
	t.Cleanup(a.closePreviewTunnels)
	opener := &fakePreviewOpener{open: func(previewOpenCall) (remote.StreamConn, error) {
		return nil, errors.New("host offline <x>")
	}}

	tun, err := a.acquirePreviewTunnel(t.Context(), opener, "0123456789abcdef", "workspace <host>", previewTarget{host: "localhost", port: 45913})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}

	conn, err := net.Dial("tcp4", "127.0.0.1:"+strconv.Itoa(tun.localPort))
	if err != nil {
		t.Fatalf("dial preview: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")); err != nil {
		t.Fatalf("write request: %v", err)
	}
	raw, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "HTTP/1.1 502 Bad Gateway") {
		t.Fatalf("response = %q, want a 502", text)
	}
	if !strings.Contains(text, "workspace &lt;host&gt;") || !strings.Contains(text, "host offline &lt;x&gt;") {
		t.Fatalf("response lost the refusal context: %q", text)
	}
}

func TestPreviewTunnelWithoutAConnectionFails(t *testing.T) {
	if _, err := openPreviewTunnelStream(t.Context(), nil, "0123456789abcdef", "localhost", 45913); err == nil {
		t.Fatal("openPreviewTunnelStream(nil) returned no error")
	}
}

type fakePreviewProxyCaller struct {
	caps host.Caps
	call func(method string, params, result any) error
}

func (f *fakePreviewProxyCaller) Caps() host.Caps { return f.caps }

func (f *fakePreviewProxyCaller) Call(_ context.Context, method string, params, result any) error {
	return f.call(method, params, result)
}

func TestPreviewURLWithOrigin(t *testing.T) {
	got := previewURLWithOrigin("http://localhost:5173/app?key=x%2By#frag", "http://100.85.189.110:49152")
	want := "http://100.85.189.110:49152/app?key=x%2By#frag"
	if got != want {
		t.Fatalf("previewURLWithOrigin(ipv4) = %q, want %q", got, want)
	}
	got6 := previewURLWithOrigin("http://localhost:5173/app?x=1#frag", "http://[fd7a:115c:a1e0::1]:5173")
	want6 := "http://[fd7a:115c:a1e0::1]:5173/app?x=1#frag"
	if got6 != want6 {
		t.Fatalf("previewURLWithOrigin(ipv6) = %q, want %q", got6, want6)
	}
	if gotBad := previewURLWithOrigin("http://localhost:5173/", "not-a-url"); gotBad != "" {
		t.Fatalf("previewURLWithOrigin(bad) = %q, want empty", gotBad)
	}
}

func TestOpenRemotePreviewWithProxyUsesPreviewOpenOnV10AndFallsBackOnV9(t *testing.T) {
	notified := make(chan string, 1)
	var a *App
	a = &App{
		post: func(fn func()) {
			fn()
			if len(a.notices) > 0 {
				notified <- a.notices[len(a.notices)-1].text
			}
		},
	}
	t.Cleanup(a.closePreviewTunnels)

	opened := make(chan string, 2)
	originalOpenLocalPath := openLocalPath
	openLocalPath = func(path string) error {
		opened <- path
		return nil
	}
	t.Cleanup(func() { openLocalPath = originalOpenLocalPath })

	opener := &fakePreviewOpener{open: func(previewOpenCall) (remote.StreamConn, error) {
		return nil, errors.New("tunnel should not be dialed for v10")
	}}

	var calledMethod string
	var calledParams remote.PreviewOpenParams
	v10Caller := &fakePreviewProxyCaller{
		caps: host.Caps{Version: host.HostPreviewProxyAPIVersion},
		call: func(method string, params, result any) error {
			calledMethod = method
			calledParams = params.(remote.PreviewOpenParams)
			*result.(*remote.PreviewOpenResult) = remote.PreviewOpenResult{
				URL:       "http://100.85.189.110:5173",
				Host:      "100.85.189.110",
				Port:      5173,
				Tailscale: true,
			}
			return nil
		},
	}

	a.openRemotePreviewWithProxy(v10Caller, opener, "0123456789abcdef", "vps", "http://localhost:5173/app?x=1#top", previewTarget{host: "localhost", port: 5173})

	select {
	case gotURL := <-opened:
		if gotURL != "http://100.85.189.110:5173/app?x=1#top" {
			t.Fatalf("opened URL = %q, want http://100.85.189.110:5173/app?x=1#top", gotURL)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for preview.open URL")
	}
	if calledMethod != "preview.open" || calledParams != (remote.PreviewOpenParams{Host: "localhost", Port: 5173}) {
		t.Fatalf("RPC = %s %+v", calledMethod, calledParams)
	}
	if calls := opener.opened(); len(calls) != 0 {
		t.Fatalf("v10 unexpectedly dialed tunnel opener: %+v", calls)
	}

	// RPC error on v10 notifies without falling back to tunnel opener.
	errCaller := &fakePreviewProxyCaller{
		caps: host.Caps{Version: host.HostPreviewProxyAPIVersion},
		call: func(string, any, any) error {
			return errors.New("target_unavailable")
		},
	}
	a.openRemotePreviewWithProxy(errCaller, opener, "0123456789abcdef", "vps", "http://localhost:5173/", previewTarget{host: "localhost", port: 5173})
	select {
	case noticeText := <-notified:
		if !strings.Contains(noticeText, "target_unavailable") {
			t.Fatalf("notice = %q, want target_unavailable", noticeText)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for error notice")
	}

	// v9 host falls back to the tunnel opener path.
	v9Caller := &fakePreviewProxyCaller{
		caps: host.Caps{Version: host.HostProjectTerminalsAPIVersion},
		call: func(string, any, any) error {
			t.Fatal("v9 should not call preview.open")
			return nil
		},
	}
	a.openRemotePreviewWithProxy(v9Caller, opener, "0123456789abcdef", "vps", "http://localhost:45919/legacy", previewTarget{host: "localhost", port: 45919})
	select {
	case gotURL := <-opened:
		u, err := url.Parse(gotURL)
		if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/legacy" {
			t.Fatalf("v9 fallback URL = %q (err=%v)", gotURL, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for v9 fallback URL")
	}
}
