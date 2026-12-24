package hostcore

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jijm/internal/core"
	"jijm/internal/remote"
)

type tunnelOpen struct {
	host string
	port int
}

type tunnelProbeTransport struct {
	mu      sync.Mutex
	opens   []tunnelOpen
	closed  int
	openErr error
}

func (t *tunnelProbeTransport) OpenClient(context.Context, core.ClientConfig) (core.PairedClient, error) {
	return nil, errors.New("test: OpenClient is not part of the tunnel path")
}

func (t *tunnelProbeTransport) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed++
	return nil
}

func (t *tunnelProbeTransport) OpenTunnel(_ context.Context, _ remote.ClientConfig, host string, port int) (remote.StreamConn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opens = append(t.opens, tunnelOpen{host: host, port: port})
	if t.openErr != nil {
		return nil, t.openErr
	}
	return nil, nil
}

func (t *tunnelProbeTransport) opened() []tunnelOpen {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]tunnelOpen(nil), t.opens...)
}

func (t *tunnelProbeTransport) closeCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed
}

func TestRemoteHostWorkerTunnelRidesTheSharedTransport(t *testing.T) {
	shared := &tunnelProbeTransport{}
	directBuilds := 0
	mgr := NewPairedHostManager(nil, nil, ManagerConfig{
		Transport: func(context.Context, HostRecord) (remote.Transport, error) {
			return shared, nil
		},
		DirectTransport: func() remote.Transport {
			directBuilds++
			return &tunnelProbeTransport{}
		},
	})
	w := testRemoteHostWorker(mgr, testRemoteHostRecord("0123456789abcdef", "host"))

	if _, err := w.openTunnel(t.Context(), "localhost", 5173); err != nil {
		t.Fatalf("openTunnel: %v", err)
	}
	if directBuilds != 0 {
		t.Fatalf("direct transport built %d times, want 0", directBuilds)
	}
	opens := shared.opened()
	if len(opens) != 1 || opens[0] != (tunnelOpen{host: "localhost", port: 5173}) {
		t.Fatalf("shared transport opens = %+v, want one localhost:5173", opens)
	}
}

func TestRemoteHostWorkerTunnelFallsBackToADirectTransportOnRelay(t *testing.T) {
	shared := &tunnelProbeTransport{openErr: remote.ErrTunnelNeedsDirect}
	direct := &tunnelProbeTransport{}
	directBuilds := 0
	mgr := NewPairedHostManager(nil, nil, ManagerConfig{
		Transport: func(context.Context, HostRecord) (remote.Transport, error) {
			return shared, nil
		},
		DirectTransport: func() remote.Transport {
			directBuilds++
			return direct
		},
	})
	w := testRemoteHostWorker(mgr, testRemoteHostRecord("0123456789abcdef", "host"))

	for _, port := range []int{5173, 5174} {
		if _, err := w.openTunnel(t.Context(), "127.0.0.1", port); err != nil {
			t.Fatalf("openTunnel(%d): %v", port, err)
		}
	}
	if directBuilds != 1 {
		t.Fatalf("direct transport built %d times, want 1", directBuilds)
	}
	if got := len(shared.opened()); got != 2 {
		t.Fatalf("shared transport opens = %d, want 2", got)
	}
	opens := direct.opened()
	if len(opens) != 2 || opens[0].port != 5173 || opens[1].port != 5174 {
		t.Fatalf("direct transport opens = %+v, want ports 5173 then 5174", opens)
	}
}

func TestRemoteHostWorkerTunnelUsesDirectWhenTheSharedTransportCannot(t *testing.T) {
	direct := &tunnelProbeTransport{}
	mgr := NewPairedHostManager(nil, nil, ManagerConfig{
		Transport: func(context.Context, HostRecord) (remote.Transport, error) {
			return dialTransport{open: func(context.Context, core.ClientConfig) (core.PairedClient, error) {
				return nil, errors.New("test: unused dial")
			}}, nil
		},
		DirectTransport: func() remote.Transport { return direct },
	})
	w := testRemoteHostWorker(mgr, testRemoteHostRecord("0123456789abcdef", "host"))

	if _, err := w.openTunnel(t.Context(), "localhost", 5173); err != nil {
		t.Fatalf("openTunnel: %v", err)
	}
	if opens := direct.opened(); len(opens) != 1 {
		t.Fatalf("direct transport opens = %+v, want one", opens)
	}
}

func TestPairedHostManagerOpenTunnelNamesAnUnknownOrStoppedHost(t *testing.T) {
	reg := NewHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	mgr := NewPairedHostManager(reg, nil, ManagerConfig{})

	if _, err := mgr.openTunnel(t.Context(), "0123456789abcdef", "localhost", 5173); err == nil || !strings.Contains(err.Error(), "unknown remote host") {
		t.Fatalf("openTunnel(unknown) error = %v, want unknown remote host", err)
	}
	if err := reg.Upsert(testRemoteHostRecord("0123456789abcdef", "host")); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if _, err := mgr.openTunnel(t.Context(), "0123456789abcdef", "localhost", 5173); err == nil || !strings.Contains(err.Error(), "is not running") {
		t.Fatalf("openTunnel(stopped) error = %v, want is not running", err)
	}
}

func TestRemoteHostWorkerCloseTransportReleasesBothTransports(t *testing.T) {
	shared := &tunnelProbeTransport{}
	direct := &tunnelProbeTransport{}
	w := testRemoteHostWorker(NewPairedHostManager(nil, nil, ManagerConfig{}), testRemoteHostRecord("0123456789abcdef", "host"))
	w.transport = shared
	w.tunnelTransport = direct

	w.closeTransport()

	if shared.closeCount() != 1 || direct.closeCount() != 1 {
		t.Fatalf("close counts = %d/%d, want 1/1", shared.closeCount(), direct.closeCount())
	}
	if _, err := w.openTunnel(t.Context(), "localhost", 5173); !errors.Is(err, remote.ErrClientClosed) {
		t.Fatalf("openTunnel after close error = %v, want ErrClientClosed", err)
	}
	if _, err := w.directTunnelTransport(); !errors.Is(err, remote.ErrClientClosed) {
		t.Fatalf("directTunnelTransport after close error = %v, want ErrClientClosed", err)
	}
}
