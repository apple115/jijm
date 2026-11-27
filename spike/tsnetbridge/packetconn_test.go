package tsnetbridge

import (
	"net"
	"testing"
	"time"
)

func startUDPEcho(t *testing.T) (*net.UDPConn, *net.UDPAddr) {
	t.Helper()
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	t.Cleanup(func() { server.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := server.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if _, err := server.WriteToUDP(buf[:n], addr); err != nil {
				return
			}
		}
	}()
	return server, server.LocalAddr().(*net.UDPAddr)
}

func dialUDP(t *testing.T, addr *net.UDPAddr) *net.UDPConn {
	t.Helper()
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestConnectedPacketConnRoundTrip(t *testing.T) {
	_, serverAddr := startUDPEcho(t)
	pc := NewConnectedPacketConn(dialUDP(t, serverAddr))

	wrong := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	if _, err := pc.WriteTo([]byte("hello"), wrong); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	if err := pc.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	buf := make([]byte, 64)
	n, from, err := pc.ReadFrom(buf)
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if got := string(buf[:n]); got != "hello" {
		t.Fatalf("payload = %q, want %q", got, "hello")
	}
	if from.String() != serverAddr.String() {
		t.Fatalf("remote = %q, want %q", from, serverAddr)
	}
}

func TestConnectedPacketConnWriteIgnoresAddress(t *testing.T) {
	_, serverAddr := startUDPEcho(t)
	pc := NewConnectedPacketConn(dialUDP(t, serverAddr))

	wrong := []*net.UDPAddr{
		{IP: net.IPv4(127, 0, 0, 1), Port: 1},
		{IP: net.IPv4(127, 0, 0, 1), Port: 2},
	}
	for i, addr := range wrong {
		payload := []byte{byte('a' + i)}
		if _, err := pc.WriteTo(payload, addr); err != nil {
			t.Fatalf("WriteTo %d: %v", i, err)
		}
	}
	if err := pc.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	buf := make([]byte, 64)
	for i := range wrong {
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			t.Fatalf("ReadFrom %d: %v", i, err)
		}
		if got, want := string(buf[:n]), string([]byte{byte('a' + i)}); got != want {
			t.Fatalf("echo %d = %q, want %q", i, got, want)
		}
	}
}
