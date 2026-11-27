package tsnetbridge

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

type fakeUDPDialer struct {
	addr             *net.UDPAddr
	network, address string
}

func (f *fakeUDPDialer) Dial(_ context.Context, network, address string) (net.Conn, error) {
	f.network = network
	f.address = address
	return net.DialUDP("udp", nil, f.addr)
}

func TestNodeDialQUICUsesItsUDPDialer(t *testing.T) {
	cert, fingerprint := testCertificate(t)
	ln := startQUICEcho(t, cert)
	serverAddr := ln.Addr().(*net.UDPAddr)
	dialer := &fakeUDPDialer{addr: serverAddr}
	node := &Node{dialer: dialer}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := node.DialQUIC(ctx, "127.0.0.1", serverAddr.Port, fingerprint, "jijm/1")
	if err != nil {
		t.Fatalf("DialQUIC: %v", err)
	}
	defer stream.Close()

	if dialer.network != "udp" {
		t.Fatalf("network = %q, want udp", dialer.network)
	}
	if want := net.JoinHostPort("127.0.0.1", strconv.Itoa(serverAddr.Port)); dialer.address != want {
		t.Fatalf("address = %q, want %q", dialer.address, want)
	}

	if _, err := stream.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := stream.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(stream, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := string(buf); got != "hello" {
		t.Fatalf("echo = %q, want %q", got, "hello")
	}
}
