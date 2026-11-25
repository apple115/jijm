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

func waitUDPPortFree(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("port %d still bound after Stop: %v", port, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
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

// TestHeadlessNoticesGoToWriter covers the headless notice sink: a host with
// no window must not grow an unread toast queue. With a writer installed,
// each notice becomes one prefixed stderr line; the GUI path still queues.
func TestHeadlessNoticesGoToWriter(t *testing.T) {
	var buf bytes.Buffer
	a := New("")
	a.SetHeadlessNoticeWriter(&buf)
	a.notify("移动端监听成功", false)
	a.notify("移动端监听失败：address already in use", true)

	want := "jijm-host: 移动端监听成功\n" +
		"jijm-host: error: 移动端监听失败：address already in use\n"
	if buf.String() != want {
		t.Fatalf("notice output = %q, want %q", buf.String(), want)
	}
	if len(a.notices) != 0 {
		t.Fatalf("headless notices queued for a window: %+v", a.notices)
	}

	gui := New("")
	gui.notify("设置文件损坏", true)
	if len(gui.notices) != 1 || gui.notices[0].text != "设置文件损坏" {
		t.Fatalf("GUI notices = %+v, want one queued notice", gui.notices)
	}
}

// TestPairWithoutListenerDoesNotBind covers pairing while another process
// (usually the desktop app) already owns the UDP port: pair must persist the
// device and build the URI without starting the listener or the relay.
func TestPairWithoutListenerDoesNotBind(t *testing.T) {
	settings := settingsFile(t)
	mobile := filepath.Join(filepath.Dir(settings), "mobile.json")
	t.Setenv("JIJM_MOBILE", mobile)
	port := freeUDPPort(t)
	writeMobileConfigForTest(t, mobile, false, port)
	conn, err := net.ListenPacket("udp", fmt.Sprintf(":%d", port))
	if err != nil {
		t.Fatalf("occupy UDP port %d: %v", port, err)
	}
	defer conn.Close()

	a := New("")
	t.Cleanup(a.Stop)
	uri, err := a.CreatePairingDevice("iPhone")
	if err != nil {
		t.Fatalf("CreatePairingDevice with the port occupied: %v", err)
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
	if a.mobileHost.Server != nil {
		t.Fatal("pair started a listener")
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
	if cfg.CertPEM == "" || cfg.KeyPEM == "" {
		t.Fatalf("pair did not persist a generated certificate")
	}
}

// TestPairRefusesWhileAnotherProcessOwnsTheConfigDir covers the whole-config
// save overwriting a running app's devices: pair must take the docs lock and
// leave mobile.json untouched when another jijm owns the directory.
func TestPairRefusesWhileAnotherProcessOwnsTheConfigDir(t *testing.T) {
	settings := settingsFile(t)
	mobile := filepath.Join(filepath.Dir(settings), "mobile.json")
	t.Setenv("JIJM_MOBILE", mobile)
	port := freeUDPPort(t)
	writeMobileConfigForTest(t, mobile, false, port)
	before, err := os.ReadFile(mobile)
	if err != nil {
		t.Fatalf("read mobile.json: %v", err)
	}

	docsDir := filepath.Join(filepath.Dir(settings), "docs")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatalf("create docs dir: %v", err)
	}
	other, err := openLocalDocs(docsDir)
	if err != nil {
		t.Fatalf("open docs as the running jijm: %v", err)
	}

	a := New("")
	t.Cleanup(a.Stop)
	if _, err := a.CreatePairingDevice("iPhone"); err == nil {
		t.Fatal("pair succeeded while another process owned the config dir")
	} else if !strings.Contains(err.Error(), "另一个 jijm 进程正在使用这个配置目录") {
		t.Fatalf("pair error = %v, want the config-dir-in-use message", err)
	}
	after, err := os.ReadFile(mobile)
	if err != nil {
		t.Fatalf("read mobile.json after refusal: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("pair rewrote mobile.json while another process owned the dir")
	}

	if err := other.Close(); err != nil {
		t.Fatalf("close the other docs service: %v", err)
	}
	uri, err := a.CreatePairingDevice("iPhone")
	if err != nil {
		t.Fatalf("pair after the lock was released: %v", err)
	}
	if _, err := remote.ParsePairingURI(uri); err != nil {
		t.Fatalf("parse pairing uri after release: %v", err)
	}
	cfg := readMobileConfigFile(t, mobile)
	if !cfg.Enabled || len(cfg.Devices) != 1 {
		t.Fatalf("mobile.json after pairing = %+v, want enabled with one device", cfg)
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
	waitUDPPortFree(t, port)
}
