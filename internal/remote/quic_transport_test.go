package remote

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// openTransportClients opens n logical connections on one transport and
// returns them with their hellos already consumed.
func openTransportClients(t *testing.T, transport Transport, cfg ClientConfig, n int) []*Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	clients := make([]*Client, 0, n)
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

// TestQUICTransportSharesOneConnection is the contract: one QUIC connection
// carries every logical connection when the host offers it, each stream runs
// its own handshake and event channel, and closing one leaves the other
// working.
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

	// Each stream is a full protocol connection: a call on one answers while
	// the other is idle, and both events arrive on their own channels.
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

	// Closing one logical connection cancels its stream only.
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

	// Closing the transport fails the Client it still carries.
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

// TestQUICTransportFirstDialIsSingleFlight pins the cold start: two callers
// racing on a fresh transport dial ONE QUIC connection between them. The loser
// waits for the attempt and opens a stream on its result, instead of dialing a
// second connection that would overwrite t.conn and leak outside Close.
func TestQUICTransportFirstDialIsSingleFlight(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })

	start := make(chan struct{})
	type outcome struct {
		client *Client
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

	var clients []*Client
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

// TestQUICTransportCancelledOpenKeepsConnection pins the retirement rule: a
// caller's own cancellation is not evidence that the connection died, so the
// next OpenClient opens a stream on the same connection and the Clients
// already riding it keep their stream.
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

	// The healthy connection was not retired: the next OpenClient rides it
	// instead of dialing a second QUIC connection.
	second := openTransportClients(t, transport, cfg, 1)[0]
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after a cancelled OpenClient, want 1", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i, client := range []*Client{first, second} {
		var status ShellStatusResult
		if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
			t.Fatalf("shell.status on client %d: %v", i, err)
		}
	}
}

// TestQUICTransportExpiredOpenKeepsConnection is the real retirement case: the
// server admits two streams per connection, so a third OpenClient blocks on
// stream credit until its caller's deadline expires. That deadline is a caller
// failure, not a dead connection: the transport must keep the healthy
// connection, and the next OpenClient must ride it once a credit frees up
// instead of dialing a second QUIC connection.
func TestQUICTransportExpiredOpenKeepsConnection(t *testing.T) {
	// The production host advertises 64 streams; this test needs credit
	// exhaustion, so it uses a host with two, the old cap.
	srv, _, device, certPEM := newTestServerWithStreamLimit(t, 2)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	// Both stream credits are held by live logical connections.
	clients := openTransportClients(t, transport, cfg, 2)

	blocked, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := transport.OpenClient(blocked, cfg); err == nil {
		t.Fatal("a third stream opened past the server's two-stream limit")
	}
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after an expired OpenClient, want the healthy 1", got)
	}

	// Free one credit: the next OpenClient rides the same connection.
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
	for i, client := range []*Client{clients[1], third} {
		var status ShellStatusResult
		if err := client.Call(ctx, "shell.status", nil, &status); err != nil {
			t.Fatalf("shell.status on client %d: %v", i, err)
		}
	}
}

// TestQUICTransportFallsBackForOlderHosts pins the compatibility path: a host
// that does not advertise stream sharing gets one QUIC connection per logical
// connection, exactly as before, and each still closes independently.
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

// TestQUICTransportAdmitsEveryStream checks the limit semantics: an extra
// stream needs its own admission, so a peer cannot multiply connections past
// the cap by multiplying streams. The first connection keeps working when a
// second stream is refused.
func TestQUICTransportAdmitsEveryStream(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	cfg := clientConfigForTest(t, srv, certPEM, device)

	transport := NewDirectTransport()
	t.Cleanup(func() { _ = transport.Close() })
	clients := openTransportClients(t, transport, cfg, 1)

	// Spend the per-IP handshake budget so the next stream is refused before
	// its handshake even starts.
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

// TestQUICTransportStopsWhenServerStops checks the shared failure: when the
// host goes away, both logical connections fail together, and no stream is
// left waiting.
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

// TestQUICTransportRejectsUseAfterClose checks the transport's own lifetime:
// a closed transport opens nothing and reports the typed error the app's
// fallback path looks for.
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
