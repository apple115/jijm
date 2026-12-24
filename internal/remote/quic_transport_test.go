package remote

import (
	"context"
	"encoding/json"
	"errors"
	"jijm/internal/core"
	"sync"
	"testing"
	"time"
)

func openTransportClients(t *testing.T, transport Transport, cfg ClientConfig, n int) []core.PairedClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	clients := make([]core.PairedClient, 0, n)
	for i := 0; i < n; i++ {
		client, err := transport.OpenClient(ctx, cfg)
		if err != nil {
			t.Fatalf("OpenClient %d: %v", i, err)
		}
		t.Cleanup(func() { _ = client.Close() })
		clients = append(clients, client)
	}
	for i, client := range clients {
		waitForEvent(t, client, "hello", 5*time.Second, func(json.RawMessage) {})
		if client.Err() != nil {
			t.Fatalf("client %d failed its handshake: %v", i, client.Err())
		}
	}
	return clients
}

func TestQUICTransportSharesOneConnection(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	clients := openTransportClients(t, transport, cfg, 2)

	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d, want 1 shared connection", got)
	}
	if got := srv.Connected(); got != 2 {
		t.Fatalf("connections = %d, want 2 streams", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i, client := range clients {
		var status ShellStatusResult
		if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
			t.Fatalf("shell.status on client %d: %v", i, err)
		}
		if status.State != "connected" {
			t.Fatalf("client %d status = %+v", i, status)
		}
	}

	if err := clients[0].Close(); err != nil {
		t.Fatalf("close client 0: %v", err)
	}
	select {
	case <-clients[0].Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the closed client never finished")
	}
	waitFor(t, 5*time.Second, func() bool { return srv.Connected() == 1 })
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after closing one stream, want 1", got)
	}
	var status ShellStatusResult
	if err := clients[1].Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("the sibling stream died with its peer: %v", err)
	}

	second := clients[1]
	if err := transport.Close(); err != nil {
		t.Fatalf("transport Close: %v", err)
	}
	select {
	case <-second.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the transport closed but its client stayed open")
	}
	waitFor(t, 5*time.Second, func() bool { return srv.Connected() == 0 })
}

func TestQUICTransportFirstDialIsSingleFlight(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })

	start := make(chan struct{})
	type outcome struct {
		client core.PairedClient
		err    error
	}
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			client, err := transport.OpenClient(ctx, cfg)
			outcomes <- outcome{client: client, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)

	var clients []core.PairedClient
	for out := range outcomes {
		if out.err != nil {
			t.Fatalf("concurrent OpenClient: %v", out.err)
		}
		client := out.client
		t.Cleanup(func() { _ = client.Close() })
		clients = append(clients, client)
	}
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d, want 1 shared connection", got)
	}
	if got := srv.Connected(); got != 2 {
		t.Fatalf("connections = %d, want 2 streams", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i, client := range clients {
		waitForEvent(t, client, "hello", 5*time.Second, func(json.RawMessage) {})
		if err := client.Err(); err != nil {
			t.Fatalf("client %d failed its handshake: %v", i, err)
		}
		var status ShellStatusResult
		if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
			t.Fatalf("shell.status on client %d: %v", i, err)
		}
		if status.State != "connected" {
			t.Fatalf("client %d status = %+v", i, status)
		}
	}
}

func TestQUICTransportCancelledOpenKeepsConnection(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	first := openTransportClients(t, transport, cfg, 1)[0]

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := transport.OpenClient(cancelled, cfg); err == nil {
		t.Fatal("OpenClient with a cancelled context succeeded")
	}
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after a cancelled OpenClient, want the original 1", got)
	}

	second := openTransportClients(t, transport, cfg, 1)[0]
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after a cancelled OpenClient, want 1", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i, client := range []core.PairedClient{first, second} {
		var status ShellStatusResult
		if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
			t.Fatalf("shell.status on client %d: %v", i, err)
		}
	}
}

func TestQUICTransportExpiredOpenKeepsConnection(t *testing.T) {
	srv, _, device, certPEM := newTestServerWithStreamLimit(t, 2)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })

	clients := openTransportClients(t, transport, cfg, 2)

	blocked, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := transport.OpenClient(blocked, cfg); err == nil {
		t.Fatal("a third stream opened past the server's two-stream limit")
	}
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after an expired OpenClient, want the healthy 1", got)
	}

	if err := clients[0].Close(); err != nil {
		t.Fatalf("close client 0: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool { return srv.Connected() == 1 })
	third := openTransportClients(t, transport, cfg, 1)[0]
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after reopening, want the same 1", got)
	}

	ctx, cancelCall := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelCall()
	for i, client := range []core.PairedClient{clients[1], third} {
		var status ShellStatusResult
		if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
			t.Fatalf("shell.status on client %d: %v", i, err)
		}
	}
}

func TestQUICTransportFallsBackForOlderHosts(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	srv.legacySingleStream = true
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	clients := openTransportClients(t, transport, cfg, 2)

	if got := srv.QUICConnections(); got != 2 {
		t.Fatalf("QUIC connections = %d, want one per logical connection", got)
	}
	if got := srv.Connected(); got != 2 {
		t.Fatalf("connections = %d, want 2", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := clients[0].Close(); err != nil {
		t.Fatalf("close client 0: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool { return srv.Connected() == 1 })
	var status ShellStatusResult
	if err := clients[1].Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("the second connection died with the first: %v", err)
	}
}

func TestQUICTransportAdmitsEveryStream(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	clients := openTransportClients(t, transport, cfg, 1)

	srv.mu.Lock()
	full := make([]time.Time, maxHandshakeAttempts)
	for i := range full {
		full[i] = time.Now()
	}
	srv.handshakeTimes = map[string][]time.Time{"127.0.0.1": full}
	srv.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := transport.OpenClient(ctx, cfg); err == nil {
		t.Fatal("an extra stream was admitted over the handshake budget")
	}
	if got := srv.Connected(); got != 1 {
		t.Fatalf("connections = %d, want the first stream only", got)
	}
	var status ShellStatusResult
	if err := clients[0].Call(ctx, "shell.status", nil, &status); err != nil {
		t.Fatalf("the admitted stream broke when a second was refused: %v", err)
	}
}

func TestQUICTransportStopsWhenServerStops(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	clients := openTransportClients(t, transport, cfg, 2)

	srv.Stop()
	for i, client := range clients {
		select {
		case <-client.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("client %d stayed open after the host stopped", i)
		}
	}
}

func TestQUICTransportRejectsUseAfterClose(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	if _, err := transport.OpenClient(context.Background(), cfg); err != nil {
		t.Fatalf("first OpenClient: %v", err)
	}
	if err := transport.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := transport.OpenClient(context.Background(), cfg); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("OpenClient after Close = %v, want ErrClientClosed", err)
	}
}
