package mobilehost

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// localHostRecord is the record the GUI derives from host.local.json: this
// machine, reached over a same-user socket, with no pairing secret.
func localHostRecord(socket string) HostRecord {
	return HostRecord{
		HostID:      "0123456789abcdef",
		Name:        "本机",
		Kind:        "macos",
		Local:       true,
		Socket:      socket,
		WorkspaceID: "fedcba9876543210",
		DeviceID:    "1111111111111111",
	}
}

func TestLocalHostRecordValidatesWithoutPairingSecret(t *testing.T) {
	rec := localHostRecord("/tmp/jijm-local.sock")
	if err := rec.validate(); err != nil {
		t.Fatalf("local record rejected: %v", err)
	}
	missingSocket := rec
	missingSocket.Socket = ""
	if err := missingSocket.validate(); err == nil {
		t.Fatal("local record without a socket was accepted")
	}
}

func TestLocalHostRecordConfigHasNoPairingSecret(t *testing.T) {
	rec := localHostRecord("/tmp/jijm-local.sock")
	cfg, err := ClientConfig(rec, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Local {
		t.Fatal("local record produced a network client config")
	}
	if len(cfg.Addrs) != 1 || cfg.Addrs[0] != rec.Socket {
		t.Fatalf("addrs = %v, want [%s]", cfg.Addrs, rec.Socket)
	}
	if len(cfg.PSK) != 0 || cfg.CertFingerprint != "" {
		t.Fatalf("local config carries pairing material: psk=%d fingerprint=%q", len(cfg.PSK), cfg.CertFingerprint)
	}
	if _, ok := RelayIPCConfig(rec, time.Second); ok {
		t.Fatal("local record produced a relay candidate")
	}
}

func TestLocalHostRecordDialsTheUnixSocket(t *testing.T) {
	rec := localHostRecord(filepath.Join(t.TempDir(), "missing.sock"))
	cfg, err := ClientConfig(rec, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	transport, err := (PairedHostManagerConfig{}).openTransport(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	if _, err := transport.OpenClient(context.Background(), cfg); err == nil {
		t.Fatal("dialing a missing local socket succeeded")
	} else if !strings.Contains(err.Error(), "connect") {
		t.Fatalf("error does not name a dial failure: %v", err)
	}
}

func TestHostRegistryReloadKeepsLocalDiscoveryInMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	rec := localHostRecord("/tmp/jijm-local.sock")
	registry := NewHostRegistry(path)
	if err := registry.upsert(rec); err != nil {
		t.Fatal(err)
	}
	if err := registry.load(); err != nil {
		t.Fatal(err)
	}
	got, ok := registry.get(rec.HostID)
	if !ok || !got.Local || got.Socket != rec.Socket {
		t.Fatalf("local record = %+v, found=%v", got, ok)
	}

	other := NewHostRegistry(path)
	if err := other.load(); err != nil {
		t.Fatal(err)
	}
	if _, ok := other.get(rec.HostID); ok {
		t.Fatal("the host's own peer registry contains the GUI's local connection")
	}
}
