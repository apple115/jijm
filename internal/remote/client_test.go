package remote

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/localsync"
)

// newClientTestServer starts a real QUIC server on loopback with a fresh
// certificate and returns a paired device plus the certificate fingerprint
// the client must pin.
func newClientTestServer(t *testing.T, backend Backend) (*Server, Device, string) {
	t.Helper()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("remote host")
	if err != nil {
		t.Fatal(err)
	}
	if backend == nil {
		backend = newFakeBackend()
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	fingerprint, err := CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	return srv, device, fingerprint
}

// clientTestConfig builds a config for one loopback candidate with short
// timeouts so a broken dial fails the test instead of the suite deadline.
func clientTestConfig(srv *Server, device Device, fingerprint string) ClientConfig {
	return ClientConfig{
		Addrs:            []string{srv.Addr().String()},
		CertFingerprint:  fingerprint,
		DeviceID:         device.ID,
		DeviceName:       "desktop jijm",
		PSK:              device.PSK,
		ConnectTimeout:   5 * time.Second,
		HandshakeTimeout: 5 * time.Second,
		RequestTimeout:   5 * time.Second,
	}
}

func dialClientForTest(t *testing.T, cfg ClientConfig) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := Dial(ctx, cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestClientDialAndCall(t *testing.T) {
	srv, device, fingerprint := newClientTestServer(t, nil)
	client := dialClientForTest(t, clientTestConfig(srv, device, fingerprint))

	if got := srv.Connected(); got != 1 {
		t.Fatalf("server connected = %d, want 1", got)
	}

	var status ShellStatusResult
	if err := client.Call(context.Background(), "shell.status", nil, &status); err != nil {
		t.Fatalf("shell.status: %v", err)
	}
	if status.State != "connected" || !status.Running {
		t.Fatalf("shell.status = %+v, want the fake backend's connected shell", status)
	}

	select {
	case <-client.Done():
		t.Fatalf("client finished while still healthy: %v", client.Err())
	default:
	}
	if err := client.Err(); err != nil {
		t.Fatalf("Err before Done = %v, want nil", err)
	}
}

func TestClientDialRejectsWrongCertificateFingerprint(t *testing.T) {
	srv, device, _ := newClientTestServer(t, nil)
	otherPEM, _, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	wrongFingerprint, err := CertificateFingerprint(otherPEM)
	if err != nil {
		t.Fatal(err)
	}
	cfg := clientTestConfig(srv, device, wrongFingerprint)
	cfg.ConnectTimeout = 2 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := Dial(ctx, cfg)
	if client != nil {
		_ = client.Close()
	}
	if err == nil {
		t.Fatal("Dial accepted a server whose certificate does not match the pairing fingerprint")
	}
	if !errors.Is(err, ErrCertificatePin) {
		t.Fatalf("Dial error = %v, want ErrCertificatePin", err)
	}
}

func TestClientHandshakeRejectsWrongPSK(t *testing.T) {
	srv, device, fingerprint := newClientTestServer(t, nil)
	cfg := clientTestConfig(srv, device, fingerprint)
	cfg.PSK = make([]byte, PSKSize)
	if _, err := rand.Read(cfg.PSK); err != nil {
		t.Fatal(err)
	}
	cfg.HandshakeTimeout = 2 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := Dial(ctx, cfg)
	if client != nil {
		_ = client.Close()
	}
	if err == nil {
		t.Fatal("Dial authenticated with the wrong PSK")
	}
	if !errors.Is(err, ErrHandshake) {
		t.Fatalf("Dial error = %v, want ErrHandshake", err)
	}
}

func TestClientReceivesServerEvents(t *testing.T) {
	srv, device, fingerprint := newClientTestServer(t, nil)
	client := dialClientForTest(t, clientTestConfig(srv, device, fingerprint))

	// Receiving hello proves the server installed the frame codec, so the
	// notice below cannot be dropped by the pre-auth path.
	var hello helloEvent
	waitForEvent(t, client, "hello", 5*time.Second, func(data json.RawMessage) {
		if err := json.Unmarshal(data, &hello); err != nil {
			t.Fatalf("decode hello event: %v", err)
		}
	})
	if hello.ServerVersion == "" {
		t.Fatalf("hello event has no server version: %+v", hello)
	}

	srv.Notice("pairing confirmed", true)
	var notice struct {
		Text    string `json:"text"`
		IsError bool   `json:"is_error"`
	}
	waitForEvent(t, client, "notice", 5*time.Second, func(data json.RawMessage) {
		if err := json.Unmarshal(data, &notice); err != nil {
			t.Fatalf("decode notice event: %v", err)
		}
	})
	if notice.Text != "pairing confirmed" || !notice.IsError {
		t.Fatalf("notice = %+v", notice)
	}
}

// waitForEvent reads Events until the named event arrives, failing the test
// when the channel closes or the deadline passes.
func waitForEvent(t *testing.T, client core.PairedClient, name string, timeout time.Duration, decode func(json.RawMessage)) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-client.Events():
			if !ok {
				t.Fatalf("events closed while waiting for %q: %v", name, client.Err())
			}
			if ev.Name != name {
				continue
			}
			decode(ev.Data)
			return
		case <-deadline:
			t.Fatalf("event %q did not arrive", name)
		}
	}
}

// blockingSyncBackend holds a sync request inside the server until release is
// closed, which gives the client a call that stays in flight.
type blockingSyncBackend struct {
	*fakeBackend
	startOnce sync.Once
	started   chan struct{}
	release   chan struct{}
}

func newBlockingSyncBackend() *blockingSyncBackend {
	return &blockingSyncBackend{
		fakeBackend: newFakeBackend(),
		started:     make(chan struct{}),
		release:     make(chan struct{}),
	}
}

func (b *blockingSyncBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	b.startOnce.Do(func() { close(b.started) })
	<-b.release
	return []localsync.Message{}, nil
}

func (b *blockingSyncBackend) unblock() {
	select {
	case <-b.release:
	default:
		close(b.release)
	}
}

func TestClientCloseStopsDoneAndUnblocksCallers(t *testing.T) {
	backend := newBlockingSyncBackend()
	t.Cleanup(backend.unblock)
	srv, device, fingerprint := newClientTestServer(t, backend)
	client := dialClientForTest(t, clientTestConfig(srv, device, fingerprint))

	callErr := make(chan error, 1)
	go func() {
		callErr <- client.Call(context.Background(), "sync", nil, nil)
	}()
	select {
	case <-backend.started:
	case <-time.After(5 * time.Second):
		t.Fatal("sync request never reached the backend")
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done did not close after Close")
	}
	select {
	case err := <-callErr:
		if err == nil {
			t.Fatal("in-flight Call returned nil after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight Call stayed blocked after Close")
	}
	if err := client.Err(); err != nil {
		t.Fatalf("Err after an intentional Close = %v, want nil", err)
	}
}

func TestClientCallTimesOutInsteadOfHanging(t *testing.T) {
	backend := newBlockingSyncBackend()
	t.Cleanup(backend.unblock)
	srv, device, fingerprint := newClientTestServer(t, backend)
	cfg := clientTestConfig(srv, device, fingerprint)
	cfg.RequestTimeout = 150 * time.Millisecond
	client := dialClientForTest(t, cfg)

	start := time.Now()
	err := client.Call(context.Background(), "sync", nil, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Call returned nil while the host never answered")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Call error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Call took %v to time out, want about the 150ms request timeout", elapsed)
	}

	// Releasing the host lets it answer the abandoned request; the client
	// must still pair the next response with the next request.
	backend.unblock()
	var pong struct {
		ServerMS int64 `json:"server_ms"`
	}
	if err := client.Call(context.Background(), "ping", nil, &pong); err != nil {
		t.Fatalf("ping after a timed-out call: %v", err)
	}
	if pong.ServerMS == 0 {
		t.Fatalf("ping result = %+v, want server_ms", pong)
	}
}

func TestClientConcurrentCallsEachGetTheirOwnResponse(t *testing.T) {
	srv, device, fingerprint := newClientTestServer(t, nil)
	client := dialClientForTest(t, clientTestConfig(srv, device, fingerprint))

	const calls = 32
	var wg sync.WaitGroup
	errs := make([]error, calls)
	for i := 0; i < calls; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var pong struct {
				ServerMS int64 `json:"server_ms"`
			}
			errs[i] = client.Call(context.Background(), "ping", nil, &pong)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent call %d: %v", i, err)
		}
	}
	if got := srv.Connected(); got != 1 {
		t.Fatalf("server connected = %d after concurrent calls, want 1", got)
	}
}

func TestClientCallReturnsProtocolError(t *testing.T) {
	srv, device, fingerprint := newClientTestServer(t, nil)
	client := dialClientForTest(t, clientTestConfig(srv, device, fingerprint))

	err := client.Call(context.Background(), "chat.open", map[string]any{}, nil)
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) {
		t.Fatalf("Call error = %v, want *ProtocolError", err)
	}
	if protocolErr.Code != "bad_request" {
		t.Fatalf("protocol error code = %q, want bad_request", protocolErr.Code)
	}
	select {
	case <-client.Done():
		t.Fatalf("client finished after a protocol error: %v", client.Err())
	default:
	}
}
