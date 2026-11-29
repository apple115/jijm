package tsnetbridge

import (
	"bufio"
	"context"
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

type fakeTCPDialer struct {
	mu       sync.Mutex
	networks []string
	addrs    []string
	target   string
}

func (f *fakeTCPDialer) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	f.mu.Lock()
	f.networks = append(f.networks, network)
	f.addrs = append(f.addrs, address)
	target := f.target
	f.mu.Unlock()
	if target == "" {
		target = address
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", target)
}

func TestStartPreviewProxyHTTPAndHeaders(t *testing.T) {
	var (
		mu         sync.Mutex
		gotHost    string
		gotOrigin  string
		gotReferer string
		gotURI     string
		srvPtr     *httptest.Server
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotHost = r.Host
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")
		gotURI = r.URL.RequestURI()
		mu.Unlock()
		if r.URL.Path == "/redir" {
			u, _ := url.Parse(srvPtr.URL)
			http.Redirect(w, r, "http://"+u.Host+"/dest?k=1", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("bridge-ok"))
	}))
	srvPtr = upstream
	t.Cleanup(upstream.Close)

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}

	dialer := &fakeTCPDialer{target: u.Host}
	node := &Node{dialer: dialer}
	proxy, err := node.StartPreviewProxy(u.Hostname(), port)
	if err != nil {
		t.Fatalf("StartPreviewProxy: %v", err)
	}
	t.Cleanup(func() { _ = proxy.Close() })

	proxyOrigin := fmt.Sprintf("http://127.0.0.1:%d", proxy.Port())
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequest(http.MethodGet, proxyOrigin+"/hello?x=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", proxyOrigin)
	req.Header.Set("Referer", proxyOrigin+"/home")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET proxy: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "bridge-ok" {
		t.Fatalf("body = %q, want bridge-ok", body)
	}

	mu.Lock()
	if gotHost != u.Host {
		t.Fatalf("Host = %q, want %q", gotHost, u.Host)
	}
	if gotOrigin != "http://"+u.Host {
		t.Fatalf("Origin = %q, want http://%s", gotOrigin, u.Host)
	}
	if gotReferer != "http://"+u.Host+"/home" {
		t.Fatalf("Referer = %q, want http://%s/home", gotReferer, u.Host)
	}
	if gotURI != "/hello?x=1" {
		t.Fatalf("RequestURI = %q, want /hello?x=1", gotURI)
	}
	mu.Unlock()

	redir, err := client.Get(proxyOrigin + "/redir")
	if err != nil {
		t.Fatalf("GET redir: %v", err)
	}
	_ = redir.Body.Close()
	if gotLoc := redir.Header.Get("Location"); gotLoc != proxyOrigin+"/dest?k=1" {
		t.Fatalf("Location = %q, want %q", gotLoc, proxyOrigin+"/dest?k=1")
	}

	if err := proxy.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := client.Get(proxyOrigin + "/hello"); err == nil {
		t.Fatal("proxy still reachable after Close")
	}
}

func TestStartPreviewProxyWebSocketEcho(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	port := ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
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
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	node := &Node{dialer: &fakeTCPDialer{target: ln.Addr().String()}}
	proxy, err := node.StartPreviewProxy("127.0.0.1", port)
	if err != nil {
		t.Fatalf("StartPreviewProxy: %v", err)
	}
	t.Cleanup(func() { _ = proxy.Close() })

	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", proxy.Port()), 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	reqText := fmt.Sprintf("GET /ws HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", proxy.Port())
	if _, err := io.WriteString(conn, reqText); err != nil {
		t.Fatalf("write upgrade: %v", err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("status = %q, err=%v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("echo = %q, want ping", buf)
	}
}
