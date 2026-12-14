//go:build previewprobe

package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// TestLocalPreviewProbe serves a real loopback app through the shipping client
// mirror: the ports it uses are mirrored on this client, every byte rides one
// encrypted jijm stream, and a page that fetches a second loopback port (an
// artboard's frame server) still resolves.
//
//	JIJM_PROBE_PORT=27319 go test -tags previewprobe ./internal/remote -run '^TestLocalPreviewProbe$' -count=1 -v
//
// JIJM_PROBE_BOARD_PORT mirrors the frame port too, JIJM_PROBE_MODE picks
// QUIC (default) or RelayTLS, JIJM_PROBE_BROWSER names an executable that
// receives the local URL, and JIJM_PROBE_HOLD=90s keeps the mirrors up and
// prints READY <origin>.
func TestLocalPreviewProbe(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("JIJM_PROBE_PORT"))
	if err != nil || !validTunnelPort(port) {
		t.Fatal("set JIJM_PROBE_PORT to the local app port")
	}
	mode := os.Getenv("JIJM_PROBE_MODE")
	if mode == "" {
		mode = "QUIC"
	}
	m := startMirror(t, mode, port)
	want := fetch(t, fmt.Sprintf("http://127.0.0.1:%d/index.js", port))
	if got := fetch(t, m.origin()+"/index.js"); !bytes.Equal(got, want) {
		t.Fatal("index.js differs from the host origin")
	}
	if body := fetch(t, m.origin()+"/embed/artboard/chat-centric"); bytes.Contains(body, []byte("Forbidden host")) {
		t.Fatal("host refused the mirrored authority")
	}
	t.Logf("%s mirror %s serves %d bytes of index.js", mode, m.origin(), len(want))

	if script := os.Getenv("JIJM_PROBE_BROWSER"); script != "" {
		run := exec.CommandContext(t.Context(), script, m.origin()+"/artboard/Gpoze6d1BXqmDyPQRkiUB")
		run.Stdout, run.Stderr = os.Stdout, os.Stderr
		if err := run.Run(); err != nil {
			t.Fatal(err)
		}
	}
	if board, err := strconv.Atoi(os.Getenv("JIJM_PROBE_BOARD_PORT")); err == nil {
		b := startMirror(t, mode, board)
		t.Logf("frame port %d mirrored at %s", board, b.origin())
	}
	if hold := os.Getenv("JIJM_PROBE_HOLD"); hold != "" {
		d, err := time.ParseDuration(hold)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("READY %s\n", m.origin()+"/artboard/Gpoze6d1BXqmDyPQRkiUB")
		time.Sleep(d)
	}
}

func runProbe(t *testing.T, script, url string) {
	t.Helper()
	run := exec.CommandContext(t.Context(), script, url)
	run.Stdout, run.Stderr = os.Stdout, os.Stderr
	if err := run.Run(); err != nil {
		t.Fatal(err)
	}
}

// mirror is one loopback port on the client, served by the shipping mirror.
type mirror struct {
	localPort int
	url       string
	mirror    *PreviewMirror
}

func (m *mirror) origin() string { return m.url }

// startMirror keeps the app's port number here. It binds the IPv6 loopback, so
// a probe can hold that number while the app itself owns it on 127.0.0.1.
func startMirror(t *testing.T, mode string, port int) *mirror {
	t.Helper()
	open := tunnelFor(t, mode)
	local, err := NewPreviewMirror(MirrorOptions{
		Host: "127.0.0.1",
		Port: port,
		Name: "probe",
		Bind: net.IPv6loopback,
		Open: open,
	})
	if err != nil {
		t.Fatalf("mirror %d: %v", port, err)
	}
	t.Cleanup(func() { _ = local.Close() })
	url := local.Origin()
	if local.Port() != port {
		t.Fatalf("mirror took port %d, want the app's %d", local.Port(), port)
	}
	return &mirror{localPort: port, url: url, mirror: local}
}

func tunnelFor(t *testing.T, mode string) StreamOpener {
	t.Helper()
	if mode == "RelayTLS" {
		return probeRelayTLS(t)
	}
	srv, _, device, cert := newTestServer(t)
	cfg := clientConfigForTest(t, srv, cert, device)
	cfg.HandshakeTimeout = 5 * time.Second
	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	openTransportClients(t, transport, cfg, 1)
	return func(ctx context.Context, h string, p int) (StreamConn, error) {
		return transport.(TunnelOpener).OpenTunnel(ctx, cfg, h, p)
	}
}

// probeRelayTLS carries each tunnel stream over the local WebSocket relay,
// wrapped in TLS 1.3. The shipping relay refuses plain tunnel hellos, so this
// isolated endpoint accepts them to prove the transport works.
func probeRelayTLS(t *testing.T) StreamOpener {
	t.Helper()
	srv, _, device, _ := newTestServer(t)
	cfg := clientConfigForTest(t, srv, []byte(nil), device)
	cfg.HandshakeTimeout = 5 * time.Second

	cert, key, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewTLSConfig(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("invalid probe certificate")
	}
	client := &tls.Config{RootCAs: roots, ServerName: "jijm", MinVersion: tls.VersionTLS13}

	room, worker := newFakeRelayDO(t)
	host := NewRelay(relayTestConfig(worker), t.Logf)
	err = host.Start(func(stream streamConn, addr string, closeFn func()) {
		go func() {
			defer closeFn()
			secured := tls.Server(probeConn{stream}, server)
			defer secured.Close()
			c := srv.newConn(secured, addr, func() { _ = secured.Close() }, true)
			deadline := time.Now().Add(10 * time.Second)
			if hello, ok := srv.readHello(c, deadline); ok && hello.Tunnel != nil {
				srv.serveTunnelStream(c, hello, deadline)
			}
		}()
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Stop)
	room.waitHostConnects(t, 1, 5*time.Second)
	dial := RelayClientConfig{URL: worker.URL, Room: relayTestRoom, ConnectTimeout: 5 * time.Second}.StreamDialer()
	return func(ctx context.Context, h string, p int) (StreamConn, error) {
		raw, err := dial(ctx, "ignored", "ignored")
		if err != nil {
			return nil, err
		}
		secured := tls.Client(probeConn{raw}, client)
		if err := secured.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, err
		}
		stream, err := openTunnelStream(ctx, secured, cfg, h, p)
		if err != nil {
			_ = secured.Close()
		}
		return stream, err
	}
}

// probeConn gives a tunnel stream the net.Conn identity a TLS client needs.
type probeConn struct{ StreamConn }

func (probeConn) LocalAddr() net.Addr    { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c probeConn) RemoteAddr() net.Addr { return c.LocalAddr() }
func (c probeConn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}
