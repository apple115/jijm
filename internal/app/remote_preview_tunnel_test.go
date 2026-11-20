package app

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"jijm/internal/remote"
)

// fakeTunnelTransport records tunnel opens and answers with a scripted result.
type fakeTunnelTransport struct {
	mu       sync.Mutex
	opens    int
	host     string
	port     int
	psk      []byte
	stream   remote.StreamConn
	err      error
	closed bool
	onOpen func()
}

func (t *fakeTunnelTransport) OpenClient(context.Context, remote.ClientConfig) (*remote.Client, error) {
	return nil, errors.New("fakeTunnelTransport: OpenClient not used")
}

func (t *fakeTunnelTransport) Close() error {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	return nil
}

func (t *fakeTunnelTransport) OpenTunnel(_ context.Context, cfg remote.ClientConfig, host string, port int) (remote.StreamConn, error) {
	t.mu.Lock()
	t.opens++
	t.host, t.port, t.psk = host, port, cfg.PSK
	err, stream, onOpen := t.err, t.stream, t.onOpen
	t.mu.Unlock()
	if onOpen != nil {
		onOpen()
	}
	return stream, err
}

func newTestRemoteHostWorker(mgr *remoteHostManager, rec remoteHostRecord) *remoteHostWorker {
	return &remoteHostWorker{
		mgr:     mgr,
		record:  rec,
		trigger: make(chan struct{}, 1),
		done:    make(chan struct{}),
		cancel:  func() {},
	}
}

func registerTestRemoteHost(mgr *remoteHostManager, w *remoteHostWorker) {
	mgr.mu.Lock()
	mgr.workers[w.record.HostID] = w
	mgr.mu.Unlock()
}

func TestRemoteHostOpenTunnelUsesDirectTransport(t *testing.T) {
	mgr := newRemoteHostTestManager(t, nil, nil, remoteHostManagerConfig{})
	rec := testRemoteHostRecord("a1b2c3d4e5f60718", "workspace")
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close(); _ = serverSide.Close() })
	transport := &fakeTunnelTransport{stream: clientSide}
	mgr.cfg.transport = func(context.Context, remoteHostRecord) (remote.Transport, error) {
		return transport, nil
	}
	w := newTestRemoteHostWorker(mgr, rec)
	registerTestRemoteHost(mgr, w)

	stream, err := mgr.OpenTunnel(context.Background(), rec.HostID, "127.0.0.1", 5173)
	if err != nil {
		t.Fatalf("OpenTunnel: %v", err)
	}
	if stream != clientSide {
		t.Fatal("OpenTunnel did not return the transport's stream")
	}
	transport.mu.Lock()
	defer transport.mu.Unlock()
	if transport.opens != 1 || transport.host != "127.0.0.1" || transport.port != 5173 {
		t.Fatalf("open = %d %s:%d, want 1 127.0.0.1:5173", transport.opens, transport.host, transport.port)
	}
	if len(transport.psk) != 32 {
		t.Fatalf("tunnel config PSK is %d bytes, want 32", len(transport.psk))
	}
}

func TestRemoteHostOpenTunnelFallsBackToDirectWhenRelay(t *testing.T) {
	mgr := newRemoteHostTestManager(t, nil, nil, remoteHostManagerConfig{})
	rec := testRemoteHostRecord("a1b2c3d4e5f60718", "workspace")
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close(); _ = serverSide.Close() })
	shared := &fakeTunnelTransport{err: remote.ErrTunnelNeedsDirect}
	direct := &fakeTunnelTransport{stream: clientSide}
	mgr.cfg.transport = func(context.Context, remoteHostRecord) (remote.Transport, error) {
		return shared, nil
	}
	mgr.cfg.directTransport = func() remote.Transport { return direct }
	w := newTestRemoteHostWorker(mgr, rec)
	registerTestRemoteHost(mgr, w)

	stream, err := mgr.OpenTunnel(context.Background(), rec.HostID, "127.0.0.1", 5173)
	if err != nil {
		t.Fatalf("OpenTunnel: %v", err)
	}
	if stream != clientSide {
		t.Fatal("OpenTunnel did not return the direct transport's stream")
	}
	direct.mu.Lock()
	opens := direct.opens
	direct.mu.Unlock()
	if opens != 1 {
		t.Fatalf("direct transport opened %d tunnels, want 1", opens)
	}

	// The fallback transport is the worker's and dies with it.
	w.closeTransport()
	direct.mu.Lock()
	closed := direct.closed
	direct.mu.Unlock()
	if !closed {
		t.Fatal("worker stop left the direct tunnel transport open")
	}
}

func TestRemoteHostOpenTunnelUnknownHost(t *testing.T) {
	mgr := newRemoteHostTestManager(t, nil, nil, remoteHostManagerConfig{})
	if _, err := mgr.OpenTunnel(context.Background(), "fedcba9876543210", "127.0.0.1", 5173); err == nil {
		t.Fatal("OpenTunnel accepted an unknown host")
	}
}
