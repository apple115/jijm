package remote

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestOpenTunnelOverSharedQUIC(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	_, port := startTunnelEcho(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	// One ordinary client first: its handshake publishes the shared connection
	// the tunnel stream is supposed to ride.
	client := openTransportClients(t, transport, cfg, 1)[0]

	opener, ok := transport.(TunnelOpener)
	if !ok {
		t.Fatal("direct transport does not implement TunnelOpener")
	}
	stream, err := opener.OpenTunnel(context.Background(), cfg, "127.0.0.1", port)
	if err != nil {
		t.Fatalf("OpenTunnel: %v", err)
	}
	t.Cleanup(func() { _ = stream.Close() })

	payload := []byte("through the tunnel")
	if _, err := stream.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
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

	// The tunnel closing must leave the shared connection and its logical
	// clients alone.
	if err := stream.Close(); err != nil {
		t.Fatalf("close tunnel: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var status ShellStatusResult
	if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("shell.status after the tunnel closed: %v", err)
	}
}

func TestOpenTunnelDialsItsOwnDirectConnection(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	_, port := startTunnelEcho(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	opener := transport.(TunnelOpener)

	stream, err := opener.OpenTunnel(context.Background(), cfg, "127.0.0.1", port)
	if err != nil {
		t.Fatalf("OpenTunnel: %v", err)
	}
	defer stream.Close()
	payload := []byte("first use dials")
	if _, err := stream.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(stream, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("echo = %q, want %q", got, payload)
	}
}

func TestRelayOpenTunnelNeedsDirect(t *testing.T) {
	dialed := false
	transport := NewRelayTransport(RelayClientConfig{URL: "wss://relay.invalid", Room: "room"}, func(context.Context, ClientConfig) (*Client, error) {
		dialed = true
		return nil, errors.New("must not dial")
	})
	opener, ok := transport.(TunnelOpener)
	if !ok {
		t.Fatal("relay transport does not implement TunnelOpener")
	}
	if _, err := opener.OpenTunnel(context.Background(), ClientConfig{}, "127.0.0.1", 5173); !errors.Is(err, ErrTunnelNeedsDirect) {
		t.Fatalf("OpenTunnel = %v, want ErrTunnelNeedsDirect", err)
	}
	if dialed {
		t.Fatal("relay transport dialed for a tunnel")
	}
}

func TestDirectTunnelAddrsSkipsRelayAndLoopback(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"skips the relay and the host's own loopback", []string{RelayCandidateAddr, "100.64.0.7:7600", "127.0.0.1:7600", "localhost:7600"}, []string{"100.64.0.7:7600"}},
		{"keeps loopback when nothing else is left", []string{"127.0.0.1:7600"}, []string{"127.0.0.1:7600"}},
		{"keeps order and dedupes", []string{"100.64.0.7:7600", "100.64.0.7:7600", "192.168.1.9:7600"}, []string{"100.64.0.7:7600", "192.168.1.9:7600"}},
		{"only the relay means no direct candidate", []string{RelayCandidateAddr}, nil},
	}
	for _, tc := range cases {
		got := directTunnelAddrs(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
				break
			}
		}
	}
}
