package app

import (
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"

	"jijm/internal/remote"
)

const relayTestURL = "https://jijm-relay.example.workers.dev"

// fakeMobileRelay records what the app asks the relay to do.
type fakeMobileRelay struct {
	mu        sync.Mutex
	cfg       remote.RelayConfig
	created   int
	starts    int
	stops     int
	connected bool
	lastErr   string
	startErr  error
	serve     func(remote.StreamConn, string, func())
}

func (f *fakeMobileRelay) Start(serve func(remote.StreamConn, string, func())) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.serve = serve
	f.starts++
	return nil
}

func (f *fakeMobileRelay) Stop() {
	f.mu.Lock()
	f.stops++
	f.connected = false
	f.mu.Unlock()
}

func (f *fakeMobileRelay) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakeMobileRelay) LastError() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastErr
}

func (f *fakeMobileRelay) state() (cfg remote.RelayConfig, created, starts, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, f.created, f.starts, f.stops
}

func installFakeMobileRelay(t *testing.T, f *fakeMobileRelay) {
	t.Helper()
	old := newMobileRelay
	t.Cleanup(func() { newMobileRelay = old })
	newMobileRelay = func(cfg remote.RelayConfig, logf func(string, ...any)) mobileRelayAPI {
		f.mu.Lock()
		f.cfg = cfg
		f.created++
		f.mu.Unlock()
		return f
	}
}

// startMobileForRelay brings up the listener against the fakes.
func startMobileForRelay(t *testing.T) (*App, *fakeMobileServer, *fakeMobileRelay) {
	t.Helper()
	mobileConfigFile(t)
	server := &fakeMobileServer{}
	installFakeMobileServer(t, server)
	relay := &fakeMobileRelay{}
	installFakeMobileRelay(t, relay)
	a := New("")
	a.mobileHost.Config.Port = remote.DefaultPort
	if err := a.setMobileEnabled(true); err != nil {
		t.Fatalf("enable mobile: %v", err)
	}
	t.Cleanup(func() { a.stopMobile() })
	return a, server, relay
}

func TestMobileRelayGeneratesCredentialsOnFirstEnable(t *testing.T) {
	a, server, relay := startMobileForRelay(t)

	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatalf("set relay URL: %v", err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatalf("enable relay: %v", err)
	}
	if !a.mobileHost.Config.Relay.Enabled {
		t.Fatal("relay config is not enabled")
	}
	if !remote.ValidRelayRoom(a.mobileHost.Config.Relay.Room) {
		t.Fatalf("room = %q, want 32 lowercase hex", a.mobileHost.Config.Relay.Room)
	}
	key, err := base64.RawURLEncoding.DecodeString(a.mobileHost.Config.Relay.HostKey)
	if err != nil || len(key) != 32 {
		t.Fatalf("host key = %q, want 32 base64url bytes", a.mobileHost.Config.Relay.HostKey)
	}

	cfg, created, starts, _ := relay.state()
	if created != 1 || starts != 1 {
		t.Fatalf("relay created=%d starts=%d, want 1/1", created, starts)
	}
	if cfg.URL != relayTestURL || cfg.Room != a.mobileHost.Config.Relay.Room || cfg.HostKey != a.mobileHost.Config.Relay.HostKey {
		t.Fatalf("relay config = %+v", cfg)
	}

	// The running server learned the endpoint, so links and hello carry it.
	scfg, _, _, _ := fakeServerSnapshot(server)
	if scfg.RelayURL != relayTestURL || scfg.Room != a.mobileHost.Config.Relay.Room {
		t.Fatalf("server relay = %q room = %q", scfg.RelayURL, scfg.Room)
	}

	// A fresh pairing link carries relay and room.
	if err := a.newMobileDevice(); err != nil {
		t.Fatalf("new device: %v", err)
	}
	pairing, err := remote.ParsePairingURI(a.mobilePairing.uri)
	if err != nil {
		t.Fatalf("parse pairing: %v", err)
	}
	// The link carries the canonical wss base the phone accepts (spec §9.3).
	wantRelay := "wss://jijm-relay.example.workers.dev"
	if pairing.Relay != wantRelay || pairing.Room != a.mobileHost.Config.Relay.Room {
		t.Fatalf("pairing relay = %q room = %q, want %q", pairing.Relay, pairing.Room, wantRelay)
	}

	// The credentials are persisted, so a restart reuses them.
	cfgFile := readMobileConfigFile(t, mobilePath())
	if cfgFile.Relay.Room != a.mobileHost.Config.Relay.Room || cfgFile.Relay.HostKey != a.mobileHost.Config.Relay.HostKey {
		t.Fatalf("mobile.json relay = %+v", cfgFile.Relay)
	}
}

func TestMobileRelayRequiresHTTPSURL(t *testing.T) {
	a, _, relay := startMobileForRelay(t)

	if err := a.setMobileRelayEnabled(true); err == nil {
		t.Fatal("relay enabled without a URL")
	}
	for _, bad := range []string{"http://relay.example", "ws://relay.example", "relay.example", "ftp://relay.example"} {
		if err := a.setMobileRelayURL(bad); err == nil {
			t.Fatalf("URL %q was accepted", bad)
		}
	}
	if a.mobileHost.Config.Relay.Enabled {
		t.Fatal("a refused URL left the relay enabled")
	}
	if _, _, starts, _ := relay.state(); starts != 0 {
		t.Fatalf("relay started %d times for refused configs", starts)
	}
}

func TestMobileRelayStopsAndRestartsWithMobileServer(t *testing.T) {
	a, _, relay := startMobileForRelay(t)
	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatal(err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatal(err)
	}

	if err := a.setMobileEnabled(false); err != nil {
		t.Fatalf("disable mobile: %v", err)
	}
	if a.mobileHost.Relay != nil {
		t.Fatal("relay still installed after mobile was disabled")
	}
	if _, _, _, stops := relay.state(); stops != 1 {
		t.Fatalf("relay stops = %d, want 1", stops)
	}

	if err := a.setMobileEnabled(true); err != nil {
		t.Fatalf("re-enable mobile: %v", err)
	}
	if a.mobileHost.Relay == nil {
		t.Fatal("relay did not restart with the mobile server")
	}
	if _, created, starts, _ := relay.state(); created != 2 || starts != 2 {
		t.Fatalf("relay created=%d starts=%d, want 2/2", created, starts)
	}
}

func TestMobileRelayRegenerateRotatesRoomAndKey(t *testing.T) {
	a, server, relay := startMobileForRelay(t)
	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatal(err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatal(err)
	}
	oldRoom, oldKey := a.mobileHost.Config.Relay.Room, a.mobileHost.Config.Relay.HostKey

	if err := a.regenerateMobileRelayRoom(); err != nil {
		t.Fatalf("regenerate room: %v", err)
	}
	if a.mobileHost.Config.Relay.Room == oldRoom || a.mobileHost.Config.Relay.HostKey == oldKey {
		t.Fatal("regenerate did not rotate room and host key")
	}
	if !remote.ValidRelayRoom(a.mobileHost.Config.Relay.Room) {
		t.Fatalf("new room = %q", a.mobileHost.Config.Relay.Room)
	}
	cfg, _, starts, _ := relay.state()
	if cfg.Room != a.mobileHost.Config.Relay.Room || cfg.HostKey != a.mobileHost.Config.Relay.HostKey {
		t.Fatalf("restarted relay config = %+v", cfg)
	}
	if starts != 2 {
		t.Fatalf("relay starts = %d, want 2 (one restart)", starts)
	}
	scfg, _, _, _ := fakeServerSnapshot(server)
	if scfg.Room != a.mobileHost.Config.Relay.Room {
		t.Fatalf("server room = %q, want %q", scfg.Room, a.mobileHost.Config.Relay.Room)
	}
}

func TestMobileRelayURLChangeRestartsOnlyRelay(t *testing.T) {
	a, server, relay := startMobileForRelay(t)
	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatal(err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatal(err)
	}
	_, serverStarts, _, _ := fakeServerSnapshot(server)

	const changed = "https://second-relay.example.workers.dev"
	if err := a.setMobileRelayURL(changed); err != nil {
		t.Fatalf("change relay URL: %v", err)
	}
	if got := a.mobileHost.Config.Relay.URL; got != changed {
		t.Fatalf("relay URL = %q, want %q", got, changed)
	}
	if _, _, starts, _ := relay.state(); starts != 2 {
		t.Fatalf("relay starts = %d, want 2", starts)
	}
	// The QUIC listener keeps running: existing connections are untouched.
	cfg, starts, _, _ := fakeServerSnapshot(server)
	if starts != serverStarts {
		t.Fatalf("mobile server restarted for a relay URL change: %d -> %d", serverStarts, starts)
	}
	if cfg.RelayURL != changed {
		t.Fatalf("server relay URL = %q, want %q", cfg.RelayURL, changed)
	}
}

func TestMobileRelayStatusText(t *testing.T) {
	a, _, relay := startMobileForRelay(t)

	if label, _, _ := a.mobileRelayStatusText(lightAppearance); label != "未启用" {
		t.Fatalf("disabled status = %q", label)
	}
	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatal(err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatal(err)
	}
	if label, _, _ := a.mobileRelayStatusText(lightAppearance); label != "连接中" {
		t.Fatalf("connecting status = %q", label)
	}
	relay.mu.Lock()
	relay.lastErr = "dial failed"
	relay.mu.Unlock()
	if label, _, _ := a.mobileRelayStatusText(lightAppearance); label != "连接失败" {
		t.Fatalf("failed status = %q", label)
	}
	relay.mu.Lock()
	relay.connected = true
	relay.lastErr = ""
	relay.mu.Unlock()
	if label, _, _ := a.mobileRelayStatusText(lightAppearance); label != "已连接" {
		t.Fatalf("connected status = %q", label)
	}
}

func TestMobileRelayStartFailureKeepsOldConfig(t *testing.T) {
	a, _, relay := startMobileForRelay(t)
	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatal(err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatal(err)
	}
	relay.mu.Lock()
	relay.startErr = errors.New("boom")
	relay.mu.Unlock()

	const changed = "https://other.example.workers.dev"
	if err := a.setMobileRelayURL(changed); err == nil {
		t.Fatal("relay start failure was swallowed")
	}
	if a.mobileHost.Config.Relay.URL != relayTestURL {
		t.Fatalf("relay URL after failure = %q, want the old %q", a.mobileHost.Config.Relay.URL, relayTestURL)
	}
	if !a.mobileHost.Config.Relay.Enabled {
		t.Fatal("a failed restart disabled the old relay config")
	}
}

func TestMobileRelayConfigPersists(t *testing.T) {
	a, _, _ := startMobileForRelay(t)
	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatal(err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatal(err)
	}
	saved := readMobileConfigFile(t, mobilePath())

	b := New("")
	b.loadMobileConfig()
	if !b.mobileHost.Config.Relay.Enabled || b.mobileHost.Config.Relay.URL != saved.Relay.URL ||
		b.mobileHost.Config.Relay.Room != saved.Relay.Room || b.mobileHost.Config.Relay.HostKey != saved.Relay.HostKey {
		t.Fatalf("reloaded relay config = %+v, want %+v", b.mobileHost.Config.Relay, saved.Relay)
	}
	if strings.TrimSpace(b.mobileHost.Config.Relay.Room) == "" {
		t.Fatal("reloaded relay has no room")
	}
}
