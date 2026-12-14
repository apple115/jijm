package remote

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPreviewMirrorKeepsTheHostAuthority pins what a mirror has to preserve: the
// app on the host still sees its own loopback authority, so an app that refuses
// foreign authorities (Artideck answers 403 Forbidden host) keeps working even
// when this client had to take a different port.
func TestPreviewMirrorKeepsTheHostAuthority(t *testing.T) {
	port := freePort(t)
	wantAuthority := fmt.Sprintf("localhost:%d", port)

	type seen struct{ host, origin, referer string }
	var mu sync.Mutex
	var requests []seen
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, seen{r.Host, r.Header.Get("Origin"), r.Header.Get("Referer")})
		mu.Unlock()
		if r.Host != wantAuthority {
			http.Error(w, "Forbidden host", http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, "ok")
	})

	// An app already listening on the port forces the fallback port path.
	taken, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("occupy %d: %v", port, err)
	}
	t.Cleanup(func() { _ = taken.Close() })

	m, err := NewPreviewMirror(MirrorOptions{
		Host: "localhost",
		Port: port,
		Name: "workspace",
		Open: pipeOpener(handler),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if m.Port() == port {
		t.Fatalf("mirror took the occupied port %d", port)
	}

	req, err := http.NewRequest(http.MethodGet, m.Origin()+"/app?x=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", m.Origin())
	req.Header.Set("Referer", m.Origin()+"/home")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("response = %s %q", resp.Status, body)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) == 0 {
		t.Fatal("the app saw no request")
	}
	got := requests[0]
	if got.host != wantAuthority {
		t.Fatalf("Host = %q, want %q", got.host, wantAuthority)
	}
	if got.origin != "http://"+wantAuthority {
		t.Fatalf("Origin = %q, want http://%s", got.origin, wantAuthority)
	}
	if got.referer != "http://"+wantAuthority+"/home" {
		t.Fatalf("Referer = %q, want the host's own origin", got.referer)
	}
}

func TestPreviewMirrorKeepsThePortWhenItIsFree(t *testing.T) {
	port := freePort(t)
	m, err := NewPreviewMirror(MirrorOptions{Host: "127.0.0.1", Port: port, Open: pipeOpener(http.NotFoundHandler())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if m.Port() != port {
		t.Fatalf("mirror port = %d, want the app's %d", m.Port(), port)
	}
	if want := fmt.Sprintf("http://127.0.0.1:%d", port); m.Origin() != want {
		t.Fatalf("origin = %q, want %q", m.Origin(), want)
	}
}

// TestPreviewMirrorServesASecondPort walks the shape an artboard has: the page
// fetches a second loopback port, and both ports are mirrored.
func TestPreviewMirrorServesASecondPort(t *testing.T) {
	main, board := freePort(t), freePort(t)
	if main == board {
		t.Skip("the two free ports collided")
	}
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<iframe src="http://localhost:%d/frame"></iframe>`, board)
	})
	frame := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "frame ok")
	})
	mainMirror, err := NewPreviewMirror(MirrorOptions{Host: "localhost", Port: main, Open: pipeOpener(page)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mainMirror.Close() })
	boardMirror, err := NewPreviewMirror(MirrorOptions{Host: "localhost", Port: board, Open: pipeOpener(frame)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = boardMirror.Close() })

	pageBody := string(fetch(t, mainMirror.Origin()+"/"))
	if want := fmt.Sprintf("http://localhost:%d/frame", board); !strings.Contains(pageBody, want) {
		t.Fatalf("page = %q, want a frame at %s", pageBody, want)
	}
	if body := string(fetch(t, boardMirror.Origin()+"/frame")); body != "frame ok" {
		t.Fatalf("frame port served %q", body)
	}
}

func fetch(t *testing.T, url string) []byte {
	t.Helper()
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s %s", url, resp.Status, data)
	}
	return data
}

// pipeOpener runs an HTTP handler over one in-memory stream per connection, so a
// test needs no listener for the app itself.
func pipeOpener(handler http.Handler) StreamOpener {
	return func(context.Context, string, int) (StreamConn, error) {
		server, client := net.Pipe()
		go func() {
			defer server.Close()
			_ = (&http.Server{Handler: handler}).Serve(&oneConnListener{conn: server})
		}()
		return client, nil
	}
}

// oneConnListener serves the single connection it was built with.
type oneConnListener struct {
	conn net.Conn
	once sync.Once
	done chan struct{}
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	accepted := false
	l.once.Do(func() { accepted = true })
	if !accepted {
		<-l.done
	}
	return l.conn, nil
}

func (l *oneConnListener) Close() error {
	if l.done != nil {
		close(l.done)
	}
	return nil
}

func (l *oneConnListener) Addr() net.Addr { return l.conn.LocalAddr() }

// freePort reserves a port, then releases it so a mirror can take the number.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}
