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
	a.mobile.Port = remote.DefaultPort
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
	if !a.mobile.Relay.Enabled {
		t.Fatal("relay config is not enabled")
	}
	if !remote.ValidRelayRoom(a.mobile.Relay.Room) {
		t.Fatalf("room = %q, want 32 lowercase hex", a.mobile.Relay.Room)
	}
	key, err := base64.RawURLEncoding.DecodeString(a.mobile.Relay.HostKey)
	if err != nil || len(key) != 32 {
		t.Fatalf("host key = %q, want 32 base64url bytes", a.mobile.Relay.HostKey)
	}

	cfg, created, starts, _ := relay.state()
	if created != 1 || starts != 1 {
		t.Fatalf("relay created=%d starts=%d, want 1/1", created, starts)
	}
	if cfg.URL != relayTestURL || cfg.Room != a.mobile.Relay.Room || cfg.HostKey != a.mobile.Relay.HostKey {
		t.Fatalf("relay config = %+v", cfg)
	}

	// The running server learned the endpoint, so links and hello carry it.
	scfg, _, _, _ := fakeServerSnapshot(server)
	if scfg.RelayURL != relayTestURL || scfg.Room != a.mobile.Relay.Room {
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
	if pairing.Relay != wantRelay || pairing.Room != a.mobile.Relay.Room {
		t.Fatalf("pairing relay = %q room = %q, want %q", pairing.Relay, pairing.Room, wantRelay)
	}

	// The credentials are persisted, so a restart reuses them.
	cfgFile := readMobileConfigFile(t, mobilePath())
	if cfgFile.Relay.Room != a.mobile.Relay.Room || cfgFile.Relay.HostKey != a.mobile.Relay.HostKey {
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
	if a.mobile.Relay.Enabled {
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
	if a.mobileRelay != nil {
		t.Fatal("relay still installed after mobile was disabled")
	}
	if _, _, _, stops := relay.state(); stops != 1 {
		t.Fatalf("relay stops = %d, want 1", stops)
	}

	if err := a.setMobileEnabled(true); err != nil {
		t.Fatalf("re-enable mobile: %v", err)
	}
	if a.mobileRelay == nil {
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
	oldRoom, oldKey := a.mobile.Relay.Room, a.mobile.Relay.HostKey

	if err := a.regenerateMobileRelayRoom(); err != nil {
		t.Fatalf("regenerate room: %v", err)
	}
	if a.mobile.Relay.Room == oldRoom || a.mobile.Relay.HostKey == oldKey {
		t.Fatal("regenerate did not rotate room and host key")
	}
	if !remote.ValidRelayRoom(a.mobile.Relay.Room) {
		t.Fatalf("new room = %q", a.mobile.Relay.Room)
	}
	cfg, _, starts, _ := relay.state()
	if cfg.Room != a.mobile.Relay.Room || cfg.HostKey != a.mobile.Relay.HostKey {
		t.Fatalf("restarted relay config = %+v", cfg)
	}
	if starts != 2 {
		t.Fatalf("relay starts = %d, want 2 (one restart)", starts)
	}
	scfg, _, _, _ := fakeServerSnapshot(server)
	if scfg.Room != a.mobile.Relay.Room {
		t.Fatalf("server room = %q, want %q", scfg.Room, a.mobile.Relay.Room)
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
	if got := a.mobile.Relay.URL; got != changed {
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
	if a.mobile.Relay.URL != relayTestURL {
		t.Fatalf("relay URL after failure = %q, want the old %q", a.mobile.Relay.URL, relayTestURL)
	}
	if !a.mobile.Relay.Enabled {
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
	if !b.mobile.Relay.Enabled || b.mobile.Relay.URL != saved.Relay.URL ||
		b.mobile.Relay.Room != saved.Relay.Room || b.mobile.Relay.HostKey != saved.Relay.HostKey {
		t.Fatalf("reloaded relay config = %+v, want %+v", b.mobile.Relay, saved.Relay)
	}
	if strings.TrimSpace(b.mobile.Relay.Room) == "" {
		t.Fatal("reloaded relay has no room")
	}
}

// TestMobileRelayComputerOptInDefaultsOffAndSyncs is spec §12.5: mirroring
// over the relay is off until the person turns it on, and toggling it must
// not restart the relay (that would drop the phone).
func TestMobileRelayComputerOptInDefaultsOffAndSyncs(t *testing.T) {
	a, server, relay := startMobileForRelay(t)
	if a.mobile.Relay.AllowComputer {
		t.Fatal("relay mirroring defaulted on")
	}
	if err := a.setMobileRelayURL(relayTestURL); err != nil {
		t.Fatal(err)
	}
	if err := a.setMobileRelayEnabled(true); err != nil {
		t.Fatal(err)
	}
	if scfg, _, _, _ := fakeServerSnapshot(server); scfg.AllowComputerOverRelay {
		t.Fatal("server started with relay mirroring on")
	}
	_, _, startsBefore, _ := relay.state()

	if err := a.setMobileRelayAllowComputer(true); err != nil {
		t.Fatalf("enable relay mirroring: %v", err)
	}
	if scfg, _, _, _ := fakeServerSnapshot(server); !scfg.AllowComputerOverRelay {
		t.Fatal("server did not learn the relay mirroring opt-in")
	}
	if _, _, starts, _ := relay.state(); starts != startsBefore {
		t.Fatalf("relay restarted %d times, want %d (setting must not drop phones)",
			starts-startsBefore, 0)
	}
	if saved := readMobileConfigFile(t, mobilePath()); !saved.Relay.AllowComputer {
		t.Fatal("relay mirroring opt-in was not persisted")
	}

	b := New("")
	b.loadMobileConfig()
	if !b.mobile.Relay.AllowComputer {
		t.Fatal("reloaded config lost the relay mirroring opt-in")
	}
}
