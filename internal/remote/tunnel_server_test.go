package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

// startTunnelEcho listens on a loopback TCP port and echoes every byte back.
// It stands in for a preview server that only ever bound 127.0.0.1.
func startTunnelEcho(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	_, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("port: %v", err)
	}
	return ln, port
}

// dialTunnelStream opens one fresh QUIC connection and sends a tunnel hello
// with a proof over the exact target written in the hello.
func dialTunnelStream(t *testing.T, srv *Server, certPEM []byte, device Device, host string, port int, nonce string) (*quic.Conn, *quic.Stream) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, srv.Addr().String(), pinningTLSConfig(t, certPEM), &quic.Config{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseWithError(0, "") })
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	hello := map[string]any{
		"t": "hello", "v": 1, "device_id": device.ID, "device_name": device.Name,
		"c_nonce": nonce,
		"proof":   base64.RawURLEncoding.EncodeToString(TunnelProof(device.PSK, 1, device.ID, nonce, host, port)),
		"tunnel":  map[string]any{"host": host, "port": port},
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	_ = stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := stream.Write(append(raw, '\n')); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_ = stream.SetWriteDeadline(time.Time{})
	return conn, stream
}

func readTunnelAck(t *testing.T, stream *quic.Stream) tunnelAck {
	t.Helper()
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		t.Fatalf("read ack: %v", err)
	}
	var ack tunnelAck
	if err := json.Unmarshal(line, &ack); err != nil {
		t.Fatalf("decode ack %q: %v", line, err)
	}
	if ack.T != "tunnel" {
		t.Fatalf("ack type = %q, want tunnel", ack.T)
	}
	return ack
}

func TestTunnelStreamEcho(t *testing.T) {
	srv, _ := newTestSrv(t)
	_, port := startTunnelEcho(t)
	if port < 1024 {
		t.Fatalf("echo port %d is below the tunnel range", port)
	}
	_, stream := dialTunnelStream(t, srv.srv, srv.certPEM, srv.device, "127.0.0.1", port, randomNonce())
	ack := readTunnelAck(t, stream)
	if !ack.OK {
		t.Fatalf("ack = %+v, want ok", ack)
	}

	payload := []byte("ping over the tunnel")
	if _, err := stream.Write(payload); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	got := make([]byte, len(payload))
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(stream, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	_ = stream.SetReadDeadline(time.Time{})
	if string(got) != string(payload) {
		t.Fatalf("echo = %q, want %q", got, payload)
	}

	// Closing the write side reaches the target as EOF, and the target closing
	// reaches the client as EOF: one end closing ends the other.
	if err := stream.Close(); err != nil {
		t.Fatalf("close write side: %v", err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	rest, err := io.ReadAll(stream)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		t.Fatalf("read to EOF: %v", err)
	}
	if len(rest) != 0 {
		t.Fatalf("unexpected bytes after close: %q", rest)
	}
}

func TestTunnelStreamRejectsBadProof(t *testing.T) {
	srv, _ := newTestSrv(t)
	_, port := startTunnelEcho(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, srv.srv.Addr().String(), pinningTLSConfig(t, srv.certPEM), &quic.Config{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseWithError(0, "")
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	nonce := randomNonce()
	hello := map[string]any{
		"t": "hello", "v": 1, "device_id": srv.device.ID,
		"c_nonce": nonce,
		// An ordinary hello proof is the wrong domain for a tunnel.
		"proof":  base64.RawURLEncoding.EncodeToString(HelloProof(srv.device.PSK, 1, srv.device.ID, nonce)),
		"tunnel": map[string]any{"host": "127.0.0.1", "port": port},
	}
	raw, _ := json.Marshal(hello)
	if _, err := stream.Write(append(raw, '\n')); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(2 * time.Second))
	if line, err := readHandshakeLine(stream, maxHandshakeLine); err == nil {
		t.Fatalf("bad proof got a reply: %q", line)
	}
}

func TestTunnelStreamRejectsNonLoopbackTarget(t *testing.T) {
	srv, _ := newTestSrv(t)
	_, stream := dialTunnelStream(t, srv.srv, srv.certPEM, srv.device, "10.0.0.1", 5173, randomNonce())
	ack := readTunnelAck(t, stream)
	if ack.OK {
		t.Fatal("non-loopback target was accepted")
	}
	if ack.Error == "" {
		t.Fatal("rejection carries no reason")
	}
}

func TestTunnelStreamRejectsReplayedNonce(t *testing.T) {
	srv, _ := newTestSrv(t)
	_, port := startTunnelEcho(t)
	nonce := randomNonce()
	_, first := dialTunnelStream(t, srv.srv, srv.certPEM, srv.device, "127.0.0.1", port, nonce)
	if ack := readTunnelAck(t, first); !ack.OK {
		t.Fatalf("first ack = %+v, want ok", ack)
	}
	_, second := dialTunnelStream(t, srv.srv, srv.certPEM, srv.device, "127.0.0.1", port, nonce)
	_ = second.SetReadDeadline(time.Now().Add(2 * time.Second))
	if line, err := readHandshakeLine(second, maxHandshakeLine); err == nil {
		t.Fatalf("replayed nonce got a reply: %q", line)
	}
}

// openTunnelStreamOn adds one tunnel stream to an existing QUIC connection
// and proves the given target. The stream stays open until the caller closes
// it, so several make the connection's concurrent stream count real.
func openTunnelStreamOn(t *testing.T, conn *quic.Conn, device Device, host string, port int, nonce string) *quic.Stream {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	hello := map[string]any{
		"t": "hello", "v": 1, "device_id": device.ID, "device_name": device.Name,
		"c_nonce": nonce,
		"proof":   base64.RawURLEncoding.EncodeToString(TunnelProof(device.PSK, 1, device.ID, nonce, host, port)),
		"tunnel":  map[string]any{"host": host, "port": port},
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	_ = stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := stream.Write(append(raw, '\n')); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_ = stream.SetWriteDeadline(time.Time{})
	return stream
}

func dialTunnelQUIC(t *testing.T, srv *Server, certPEM []byte) *quic.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, srv.Addr().String(), pinningTLSConfig(t, certPEM), &quic.Config{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseWithError(0, "") })
	return conn
}

func TestTunnelHandshakesUseSeparateBudget(t *testing.T) {
	srv, _ := newTestSrv(t)
	_, port := startTunnelEcho(t)
	conn := dialTunnelQUIC(t, srv.srv, srv.certPEM)
	// More than the ordinary 10 handshakes/minute limit, and more than the old
	// two-stream cap, all kept open at once.
	streams := make([]*quic.Stream, 0, 12)
	for i := 0; i < 12; i++ {
		stream := openTunnelStreamOn(t, conn, srv.device, "127.0.0.1", port, randomNonce())
		streams = append(streams, stream)
		if ack := readTunnelAck(t, stream); !ack.OK {
			t.Fatalf("tunnel %d ack = %+v, want ok", i, ack)
		}
	}
	// The strict per-IP budget is untouched, so an ordinary client still
	// completes its handshake.
	dialTestClient(t, srv.srv.Addr().String(), srv.certPEM, srv.device)
}

// TestTunnelFirstStreamUsesTunnelBudget covers the direct fallback: the app
// dials a fresh QUIC connection per browser connection, so every tunnel hello
// is that connection's first stream. It must spend the tunnel budget, not the
// strict per-IP one.
func TestTunnelFirstStreamUsesTunnelBudget(t *testing.T) {
	srv, _ := newTestSrv(t)
	_, port := startTunnelEcho(t)
	for i := 0; i < 12; i++ {
		_, stream := dialTunnelStream(t, srv.srv, srv.certPEM, srv.device, "127.0.0.1", port, randomNonce())
		if ack := readTunnelAck(t, stream); !ack.OK {
			t.Fatalf("tunnel %d ack = %+v, want ok", i, ack)
		}
		_ = stream.Close()
	}
	// None of those connections spent the strict per-IP budget.
	dialTestClient(t, srv.srv.Addr().String(), srv.certPEM, srv.device)
}

func TestTunnelConcurrentStreamLimit(t *testing.T) {
	srv, _ := newTestSrv(t)
	srv.srv.tunnelStreamLimit = 2
	_, port := startTunnelEcho(t)
	conn := dialTunnelQUIC(t, srv.srv, srv.certPEM)
	for i := 0; i < 2; i++ {
		stream := openTunnelStreamOn(t, conn, srv.device, "127.0.0.1", port, randomNonce())
		if ack := readTunnelAck(t, stream); !ack.OK {
			t.Fatalf("tunnel %d ack = %+v, want ok", i, ack)
		}
	}
	third := openTunnelStreamOn(t, conn, srv.device, "127.0.0.1", port, randomNonce())
	ack := readTunnelAck(t, third)
	if ack.OK {
		t.Fatal("third tunnel accepted past the concurrent limit")
	}
	if ack.Error == "" {
		t.Fatal("limit rejection carries no reason")
	}
}

func TestInvalidTunnelProofStillCountsStrictBudget(t *testing.T) {
	srv, _ := newTestSrv(t)
	_, port := startTunnelEcho(t)
	conn := dialTunnelQUIC(t, srv.srv, srv.certPEM)
	for i := 0; i < 10; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		stream, err := conn.OpenStreamSync(ctx)
		cancel()
		if err != nil {
			t.Fatalf("open stream %d: %v", i, err)
		}
		nonce := randomNonce()
		hello := map[string]any{
			"t": "hello", "v": 1, "device_id": srv.device.ID,
			"c_nonce": nonce,
			// The wrong proof domain: counted as a strict handshake attempt.
			"proof":  base64.RawURLEncoding.EncodeToString(HelloProof(srv.device.PSK, 1, srv.device.ID, nonce)),
			"tunnel": map[string]any{"host": "127.0.0.1", "port": port},
		}
		raw, _ := json.Marshal(hello)
		_, _ = stream.Write(append(raw, '\n'))
	}
	// The strict budget is now exhausted: a fresh connection gets no welcome.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	next, err := quic.DialAddr(ctx, srv.srv.Addr().String(), pinningTLSConfig(t, srv.certPEM), &quic.Config{})
	if err != nil {
		return // refused at the transport, which is also a rejection
	}
	defer next.CloseWithError(0, "")
	stream, err := next.OpenStreamSync(ctx)
	if err != nil {
		return
	}
	nonce := randomNonce()
	hello := map[string]any{
		"t": "hello", "v": 1, "device_id": srv.device.ID,
		"c_nonce": nonce,
		"proof":   base64.RawURLEncoding.EncodeToString(HelloProof(srv.device.PSK, 1, srv.device.ID, nonce)),
	}
	raw, _ := json.Marshal(hello)
	_, _ = stream.Write(append(raw, '\n'))
	_ = stream.SetReadDeadline(time.Now().Add(2 * time.Second))
	if line, err := readHandshakeLine(stream, maxHandshakeLine); err == nil {
		t.Fatalf("ordinary handshake accepted after the strict budget was spent: %q", line)
	}
}

// tunnelTestServer bundles the fixture pieces the tunnel tests need.
type tunnelTestServer struct {
	srv     *Server
	device  Device
	certPEM []byte
}

func newTestSrv(t *testing.T) (tunnelTestServer, *fakeBackend) {
	t.Helper()
	srv, backend, device, certPEM := newTestServer(t)
	return tunnelTestServer{srv: srv, device: device, certPEM: certPEM}, backend
}
