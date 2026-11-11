package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/remote"
)

// freeUDPPort returns a port that was free for a UDP bind a moment ago. The
// headless listener binds all interfaces at that port.
func freeUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatalf("reserve UDP port: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	if err := conn.Close(); err != nil {
		t.Fatalf("release UDP port: %v", err)
	}
	return port
}

func writeMobileConfigForTest(t *testing.T, path string, enabled bool, port int) {
	t.Helper()
	raw, err := json.Marshal(mobileConfig{Enabled: enabled, Port: port})
	if err != nil {
		t.Fatalf("marshal mobile.json: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write mobile.json: %v", err)
	}
}

// TestHeadlessStartPairsAndStops is the M5-lite contract: the app core runs
// with no window, the listener reports its state, pairing produces a URI the
// phone can parse, and Stop releases everything.
func TestHeadlessStartPairsAndStops(t *testing.T) {
	settings := settingsFile(t)
	mobile := filepath.Join(filepath.Dir(settings), "mobile.json")
	t.Setenv("JIJM_MOBILE", mobile)
	// Keep hc out of this test: a missing override makes the client fail
	// fast instead of spawning whatever hc is installed on the machine.
	t.Setenv("JIJM_HC", filepath.Join(t.TempDir(), "missing-hc"))
	port := freeUDPPort(t)
	writeMobileConfigForTest(t, mobile, true, port)

	a := New("")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.StartHeadless(ctx)

	var stopOnce sync.Once
	stop := func() { stopOnce.Do(a.Stop) }
	t.Cleanup(stop)

	if a.win != nil {
		t.Fatalf("headless app attached a window")
	}

	state := a.MobileState()
	if !state.Enabled || !state.Listening {
		t.Fatalf("mobile state = %+v, want enabled and listening", state)
	}
	if state.Port != port {
		t.Fatalf("mobile port = %d, want %d", state.Port, port)
	}
	if !strings.HasSuffix(state.Addr, fmt.Sprintf(":%d", port)) {
		t.Fatalf("mobile addr = %q, want it to end in :%d", state.Addr, port)
	}

	uri, err := a.CreatePairingDevice("iPhone")
	if err != nil {
		t.Fatalf("create pairing device: %v", err)
	}
	pairing, err := remote.ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse pairing uri: %v", err)
	}
	if pairing.DeviceName != "iPhone" {
		t.Fatalf("pairing device name = %q, want iPhone", pairing.DeviceName)
	}
	if pairing.Port != port {
		t.Fatalf("pairing port = %d, want %d", pairing.Port, port)
	}
	if len(pairing.PSK) != remote.PSKSize {
		t.Fatalf("pairing psk is %d bytes, want %d", len(pairing.PSK), remote.PSKSize)
	}
	if len(pairing.Hosts) == 0 {
		t.Fatalf("pairing has no hosts")
	}

	state = a.MobileState()
	if len(state.Devices) != 1 || state.Devices[0].Name != "iPhone" {
		t.Fatalf("mobile devices = %+v, want one iPhone", state.Devices)
	}
	if !state.Devices[0].LastSeen.IsZero() {
		t.Fatalf("new device last seen = %v, want zero", state.Devices[0].LastSeen)
	}

	cfg := readMobileConfigFile(t, mobile)
	if !cfg.Enabled {
		t.Fatalf("mobile.json enabled = false after pairing")
	}
	if len(cfg.Devices) != 1 || cfg.Devices[0].Name != "iPhone" {
		t.Fatalf("mobile.json devices = %+v, want one iPhone", cfg.Devices)
	}
	if !bytes.Equal(cfg.Devices[0].PSK, pairing.PSK) {
		t.Fatalf("mobile.json psk does not match the pairing uri")
	}

	// Background callbacks must still reach the state without a window.
	ran := make(chan struct{})
	a.submit(func() { close(ran) })
	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatalf("headless submit never ran")
	}

	stop()
	if state := a.MobileState(); state.Listening {
		t.Fatalf("listener still reported after Stop: %+v", state)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		t.Fatalf("port %d still bound after Stop: %v", port, err)
	}
	_ = conn.Close()
}
