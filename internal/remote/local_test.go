package remote

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/host"
)

// localSocketPath keeps the socket path under the kernel's ~104-byte limit;
// the generated test name in t.TempDir is already longer than that.
func localSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "jijm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "host.sock")
}

// TestLocalUnixSocketServesCallsWithoutPairing is the local transport's whole
// contract: a same-user socket accepts a client with no certificate and no
// PSK, answers a call, and delivers the same hello event a paired host does.
func TestLocalUnixSocketServesCallsWithoutPairing(t *testing.T) {
	srv := New(Config{HostAPI: host.HostAPIVersion, Domains: host.DomainsAll}, newFakeBackend(), func(fn func()) { fn() })
	path := localSocketPath(t)
	if err := srv.StartLocal(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	transport := NewLocalTransport(path)
	t.Cleanup(func() { _ = transport.Close() })
	client, err := transport.OpenClient(context.Background(), ClientConfig{
		DeviceID:   "gui-device",
		DeviceName: "jijm GUI",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var pong struct {
		ServerMS int64 `json:"server_ms"`
	}
	if err := client.Call(ctx, "ping", nil, &pong); err != nil {
		t.Fatal(err)
	}
	if pong.ServerMS == 0 {
		t.Fatal("ping returned no server time")
	}

	hello, ok := client.Hello()
	if !ok {
		t.Fatal("no hello event")
	}
	if hello.HostAPI != host.HostAPIVersion || hello.Domains != host.DomainsAll {
		t.Fatalf("hello = %+v", hello)
	}
}

func TestLocalUnixSocketDoesNotReplaceRunningHost(t *testing.T) {
	path := localSocketPath(t)
	first := New(Config{Version: "first"}, newFakeBackend(), nil)
	if err := first.StartLocal(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Stop)
	second := New(Config{}, newFakeBackend(), nil)
	t.Cleanup(second.Stop)
	if err := second.StartLocal(path); err == nil {
		t.Fatal("second host displaced the active socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	client, err := NewLocalTransport(path).OpenClient(ctx, ClientConfig{DeviceID: "gui-device"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Call(ctx, "ping", nil, nil); err != nil {
		t.Fatal(err)
	}
	if hello, ok := client.Hello(); !ok || hello.ServerVersion != "first" {
		t.Fatalf("unexpected host: %+v", hello)
	}
}

// TestLocalUnixSocketIsOwnerOnly pins the access boundary the client relies on:
// the socket file is readable and connectable only by its owner.
func TestLocalUnixSocketIsOwnerOnly(t *testing.T) {
	srv := New(Config{}, newFakeBackend(), func(fn func()) { fn() })
	path := localSocketPath(t)
	if err := srv.StartLocal(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %o, want 600", perm)
	}
}

// TestLocalUnixSocketRejectsForeignUID proves the acceptor checks peer
// credentials rather than trusting any process that can open the socket path.
func TestLocalUnixSocketRejectsForeignUID(t *testing.T) {
	srv := New(Config{}, newFakeBackend(), func(fn func()) { fn() })
	path := localSocketPath(t)
	if err := srv.StartLocal(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	srv.localUID.Store(uint32(os.Geteuid()) + 1)

	transport := NewLocalTransport(path)
	t.Cleanup(func() { _ = transport.Close() })
	_, err := transport.OpenClient(context.Background(), ClientConfig{
		DeviceID:         "gui-device",
		HandshakeTimeout: 250 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("foreign uid was accepted")
	}
}
