package remote

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func cidrAddr(t *testing.T, cidr string) net.Addr {
	t.Helper()
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatalf("ParseCIDR(%q): %v", cidr, err)
	}
	ipNet.IP = ip
	return ipNet
}

func TestChoosePreviewBindIP(t *testing.T) {
	up := net.FlagUp
	cases := []struct {
		name          string
		ifaces        []previewInterface
		wantIP        string
		wantTailscale bool
		wantErr       bool
	}{
		{
			name: "tailscale ipv4 on utun beats tailscale ipv6 and lan",
			ifaces: []previewInterface{
				{name: "en0", flags: up, addrs: []net.Addr{cidrAddr(t, "192.168.1.20/24")}},
				{name: "utun4", flags: up, addrs: []net.Addr{
					cidrAddr(t, "fd7a:115c:a1e0::1/48"),
					cidrAddr(t, "100.85.189.110/32"),
				}},
			},
			wantIP:        "100.85.189.110",
			wantTailscale: true,
		},
		{
			name: "tailscale ipv6 beats private lan",
			ifaces: []previewInterface{
				{name: "en0", flags: up, addrs: []net.Addr{cidrAddr(t, "192.168.1.20/24")}},
				{name: "tailscale0", flags: up, addrs: []net.Addr{cidrAddr(t, "fd7a:115c:a1e0::42/128")}},
			},
			wantIP:        "fd7a:115c:a1e0::42",
			wantTailscale: true,
		},
		{
			name: "lan priority 192.168 > 10 > 172.16",
			ifaces: []previewInterface{
				{name: "eth2", flags: up, addrs: []net.Addr{cidrAddr(t, "172.16.5.10/16")}},
				{name: "eth1", flags: up, addrs: []net.Addr{cidrAddr(t, "10.0.0.8/8")}},
				{name: "eth0", flags: up, addrs: []net.Addr{cidrAddr(t, "192.168.50.3/24")}},
			},
			wantIP:        "192.168.50.3",
			wantTailscale: false,
		},
		{
			name: "lan 10 beats 172.16",
			ifaces: []previewInterface{
				{name: "eth2", flags: up, addrs: []net.Addr{cidrAddr(t, "172.20.1.5/16")}},
				{name: "eth1", flags: up, addrs: []net.Addr{cidrAddr(t, "10.1.2.3/8")}},
			},
			wantIP:        "10.1.2.3",
			wantTailscale: false,
		},
		{
			name: "skips public loopback link-local down and container bridges",
			ifaces: []previewInterface{
				{name: "lo0", flags: up | net.FlagLoopback, addrs: []net.Addr{cidrAddr(t, "127.0.0.1/8")}},
				{name: "down0", flags: 0, addrs: []net.Addr{cidrAddr(t, "100.64.0.9/32")}},
				{name: "docker0", flags: up, addrs: []net.Addr{cidrAddr(t, "172.17.0.1/16")}},
				{name: "br-abc", flags: up, addrs: []net.Addr{cidrAddr(t, "192.168.99.1/24")}},
				{name: "veth123", flags: up, addrs: []net.Addr{cidrAddr(t, "10.244.0.1/24")}},
				{name: "cni0", flags: up, addrs: []net.Addr{cidrAddr(t, "10.88.0.1/16")}},
				{name: "virbr0", flags: up, addrs: []net.Addr{cidrAddr(t, "192.168.122.1/24")}},
				{name: "podman0", flags: up, addrs: []net.Addr{cidrAddr(t, "10.88.0.2/16")}},
				{name: "eth0", flags: up, addrs: []net.Addr{
					cidrAddr(t, "203.0.113.10/24"),
					cidrAddr(t, "169.254.1.2/16"),
					cidrAddr(t, "fe80::1/64"),
				}},
			},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ip, isTS, err := choosePreviewBindIP(tc.ifaces)
			if tc.wantErr {
				if !errors.Is(err, errPreviewNoAddress) {
					t.Fatalf("err = %v, want errPreviewNoAddress", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if ip.String() != tc.wantIP || isTS != tc.wantTailscale {
				t.Fatalf("got (%s, %v), want (%s, %v)", ip, isTS, tc.wantIP, tc.wantTailscale)
			}
		})
	}
}

func TestChoosePreviewBindIPFollowsTheClientNetwork(t *testing.T) {
	up := net.FlagUp
	both := []previewInterface{
		{name: "en0", flags: up, addrs: []net.Addr{cidrAddr(t, "192.168.1.20/24")}},
		{name: "utun4", flags: up, addrs: []net.Addr{cidrAddr(t, "100.85.189.110/32")}},
	}
	lanOnly := []previewInterface{
		{name: "en0", flags: up, addrs: []net.Addr{cidrAddr(t, "10.1.2.3/8")}},
	}
	tailscaleOnly := []previewInterface{
		{name: "utun4", flags: up, addrs: []net.Addr{cidrAddr(t, "100.85.189.110/32")}},
	}

	cases := []struct {
		name          string
		ifaces        []previewInterface
		client        string
		wantIP        string
		wantTailscale bool
	}{
		{
			name:   "a lan client gets the lan address",
			ifaces: both,
			client: "192.168.1.44",
			wantIP: "192.168.1.20",
		},
		{
			name:          "a tailscale client gets the tailscale address",
			ifaces:        both,
			client:        "100.64.0.7",
			wantIP:        "100.85.189.110",
			wantTailscale: true,
		},
		{
			name:          "an unknown client keeps the auto order",
			ifaces:        both,
			client:        "203.0.113.9",
			wantIP:        "100.85.189.110",
			wantTailscale: true,
		},
		{
			name:          "a relay client keeps the auto order",
			ifaces:        both,
			client:        "",
			wantIP:        "100.85.189.110",
			wantTailscale: true,
		},
		{
			name: "a lan client prefers the host address on its own subnet",
			ifaces: []previewInterface{
				{name: "en0", flags: up, addrs: []net.Addr{cidrAddr(t, "192.168.1.20/24")}},
				{name: "en1", flags: up, addrs: []net.Addr{cidrAddr(t, "10.1.2.3/8")}},
			},
			client: "10.5.6.7",
			wantIP: "10.1.2.3",
		},
		{
			name:          "a lan client falls back to tailscale when the host has no lan address",
			ifaces:        tailscaleOnly,
			client:        "192.168.1.44",
			wantIP:        "100.85.189.110",
			wantTailscale: true,
		},
		{
			name:   "a tailscale client falls back to lan when the host has no tailscale address",
			ifaces: lanOnly,
			client: "100.64.0.7",
			wantIP: "10.1.2.3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ip, isTS, err := choosePreviewBindIPForClient(tc.ifaces, net.ParseIP(tc.client))
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if ip.String() != tc.wantIP || isTS != tc.wantTailscale {
				t.Fatalf("got (%s, %v), want (%s, %v)", ip, isTS, tc.wantIP, tc.wantTailscale)
			}
		})
	}
}

func TestPreviewClientIP(t *testing.T) {
	cases := map[string]string{
		"192.168.1.44:5000":        "192.168.1.44",
		"[fd7a:115c:a1e0::7]:5000": "fd7a:115c:a1e0::7",
		"100.93.225.10":            "100.93.225.10",
		"relay":                    "",
		"":                         "",
	}
	for input, want := range cases {
		got := previewClientIP(input)
		if want == "" {
			if got != nil {
				t.Errorf("previewClientIP(%q) = %v, want nil", input, got)
			}
			continue
		}
		if got == nil || got.String() != want {
			t.Errorf("previewClientIP(%q) = %v, want %s", input, got, want)
		}
	}
}

func dialRPCClientForTest(t *testing.T, srv *Server, device Device, certPEM []byte) *Client {
	t.Helper()
	fp, err := CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	client, err := Dial(t.Context(), ClientConfig{
		Addrs:           []string{srv.Addr().String()},
		CertFingerprint: fp,
		DeviceID:        device.ID,
		DeviceName:      device.Name,
		PSK:             device.PSK,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestPreviewOpenRPCProxiesHTTPAndRewritesHeaders(t *testing.T) {
	var (
		mu          sync.Mutex
		gotHost     string
		gotOrigin   string
		gotReferer  string
		gotPathRaw  string
		upstreamPtr *httptest.Server
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotHost = r.Host
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")
		gotPathRaw = r.URL.RequestURI()
		mu.Unlock()
		if r.URL.Path == "/redirect" {
			u, _ := url.Parse(upstreamPtr.URL)
			http.Redirect(w, r, "http://localhost:"+u.Port()+"/next?a=2", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok-from-upstream"))
	}))
	upstreamPtr = upstream
	t.Cleanup(upstream.Close)

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	upstreamPort, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	srv, _, device, certPEM := newTestServer(t)
	srv.previewBindIP = "127.0.0.1"
	client := dialRPCClientForTest(t, srv, device, certPEM)

	var res PreviewOpenResult
	if err := client.Call(t.Context(), "preview.open", PreviewOpenParams{Host: "localhost", Port: upstreamPort}, &res); err != nil {
		t.Fatalf("preview.open: %v", err)
	}
	if res.Host != "127.0.0.1" || res.Port <= 0 || res.URL != fmt.Sprintf("http://127.0.0.1:%d", res.Port) {
		t.Fatalf("unexpected PreviewOpenResult: %+v", res)
	}

	// Second call for the same port reuses the same listener/URL.
	var res2 PreviewOpenResult
	if err := client.Call(t.Context(), "preview.open", PreviewOpenParams{Host: "localhost", Port: upstreamPort}, &res2); err != nil {
		t.Fatalf("second preview.open: %v", err)
	}
	if res2 != res {
		t.Fatalf("second preview.open = %+v, want %+v", res2, res)
	}

	httpClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequest(http.MethodGet, res.URL+"/app?x=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", res.URL)
	req.Header.Set("Referer", res.URL+"/page")
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("GET proxy: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "ok-from-upstream" {
		t.Fatalf("body = %q, want ok-from-upstream", body)
	}

	wantOrigin := fmt.Sprintf("http://localhost:%d", upstreamPort)
	mu.Lock()
	if gotHost != fmt.Sprintf("localhost:%d", upstreamPort) {
		t.Fatalf("upstream Host = %q, want localhost:%d", gotHost, upstreamPort)
	}
	if gotOrigin != wantOrigin {
		t.Fatalf("upstream Origin = %q, want %q", gotOrigin, wantOrigin)
	}
	if gotReferer != wantOrigin+"/page" {
		t.Fatalf("upstream Referer = %q, want %q", gotReferer, wantOrigin+"/page")
	}
	if gotPathRaw != "/app?x=1" {
		t.Fatalf("upstream RequestURI = %q, want /app?x=1", gotPathRaw)
	}
	mu.Unlock()

	// Redirect Location pointing at localhost:<port> should be rewritten to proxy origin.
	redirResp, err := httpClient.Get(res.URL + "/redirect")
	if err != nil {
		t.Fatalf("GET redirect: %v", err)
	}
	_ = redirResp.Body.Close()
	wantLocation := res.URL + "/next?a=2"
	if gotLoc := redirResp.Header.Get("Location"); gotLoc != wantLocation {
		t.Fatalf("Location = %q, want %q", gotLoc, wantLocation)
	}

	// Stopping the server closes the proxy listener.
	srv.Stop()
	if _, err := httpClient.Get(res.URL + "/app"); err == nil {
		t.Fatal("proxy remained reachable after Server.Stop")
	}
}

func TestPreviewOpenRPCWebSocketRoundTrip(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	upstreamPort := ln.Addr().(*net.TCPAddr).Port

	var gotUpgrade string
	var gotHost string
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotUpgrade = r.Header.Get("Upgrade")
		gotHost = r.Host
		mu.Unlock()
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hijacker.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		_, _ = io.Copy(conn, rw)
	})
	httpSrv := &http.Server{Handler: mux}
	go func() { _ = httpSrv.Serve(ln) }()
	t.Cleanup(func() { _ = httpSrv.Close() })

	srv, _, device, certPEM := newTestServer(t)
	srv.previewBindIP = "127.0.0.1"
	client := dialRPCClientForTest(t, srv, device, certPEM)

	var res PreviewOpenResult
	if err := client.Call(t.Context(), "preview.open", PreviewOpenParams{Host: "localhost", Port: upstreamPort}, &res); err != nil {
		t.Fatalf("preview.open: %v", err)
	}

	conn, err := net.DialTimeout("tcp", net.JoinHostPort(res.Host, strconv.Itoa(res.Port)), 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	reqText := fmt.Sprintf("GET /ws HTTP/1.1\r\nHost: %s:%d\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", res.Host, res.Port)
	if _, err := io.WriteString(conn, reqText); err != nil {
		t.Fatalf("write upgrade: %v", err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		t.Fatalf("upgrade status = %q, err=%v", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read header: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}

	if _, err := io.WriteString(conn, "hello ws"); err != nil {
		t.Fatalf("write ws payload: %v", err)
	}
	echo := make([]byte, len("hello ws"))
	if _, err := io.ReadFull(br, echo); err != nil {
		t.Fatalf("read ws echo: %v", err)
	}
	if string(echo) != "hello ws" {
		t.Fatalf("ws echo = %q, want hello ws", echo)
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.EqualFold(gotUpgrade, "websocket") {
		t.Fatalf("upstream Upgrade = %q, want websocket", gotUpgrade)
	}
	if gotHost != fmt.Sprintf("localhost:%d", upstreamPort) {
		t.Fatalf("upstream Host = %q, want localhost:%d", gotHost, upstreamPort)
	}
}

func TestPreviewOpenRPCErrors(t *testing.T) {
	// Reserve an unused loopback port by listening and closing immediately.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	srv, _, device, certPEM := newTestServer(t)
	srv.previewBindIP = "127.0.0.1"
	client := dialRPCClientForTest(t, srv, device, certPEM)

	var res PreviewOpenResult
	err = client.Call(t.Context(), "preview.open", PreviewOpenParams{Host: "127.0.0.1", Port: deadPort}, &res)
	var protoErr *ProtocolError
	if !errors.As(err, &protoErr) || protoErr.Code != "target_unavailable" {
		t.Fatalf("dead port err = %v, want ProtocolError{Code: target_unavailable}", err)
	}
	srv.previewProxies.mu.Lock()
	count := len(srv.previewProxies.proxies)
	srv.previewProxies.mu.Unlock()
	if count != 0 {
		t.Fatalf("proxies count = %d after failed probe, want 0", count)
	}

	for _, bad := range []PreviewOpenParams{
		{Host: "example.com", Port: 5173},
		{Host: "127.0.0.1", Port: 80},
		{Host: "127.0.0.1", Port: 70000},
	} {
		err = client.Call(t.Context(), "preview.open", bad, &res)
		if !errors.As(err, &protoErr) || protoErr.Code != "bad_request" {
			t.Fatalf("bad target %+v err = %v, want bad_request", bad, err)
		}
	}
}

func TestPreviewProxyIdleReaperAndActiveProtection(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		_, _ = w.Write([]byte("done"))
	}))
	t.Cleanup(upstream.Close)

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	mgr := newPreviewProxyManager()
	mgr.idleTTL = 50 * time.Millisecond
	mgr.reapInterval = 15 * time.Millisecond
	t.Cleanup(mgr.Close)

	res, err := mgr.open(context.Background(), "localhost", port, "127.0.0.1", nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	reqDone := make(chan error, 1)
	go func() {
		resp, getErr := http.Get(res.URL + "/slow")
		if getErr == nil {
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
		reqDone <- getErr
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("slow request did not start")
	}

	// Wait longer than idleTTL while request is in flight: proxy must stay alive.
	time.Sleep(110 * time.Millisecond)
	mgr.mu.Lock()
	aliveDuringReq := len(mgr.proxies)
	mgr.mu.Unlock()
	if aliveDuringReq != 1 {
		close(release)
		t.Fatalf("proxies count while request active = %d, want 1", aliveDuringReq)
	}

	close(release)
	if err := <-reqDone; err != nil {
		t.Fatalf("in-flight request failed: %v", err)
	}

	// Once idle longer than idleTTL, reaper must close and remove the entry.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		n := len(mgr.proxies)
		mgr.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("idle preview proxy was not reaped")
}
