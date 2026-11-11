package main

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

func writeMobileFile(t *testing.T, path string, enabled bool, port int) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"enabled": enabled, "port": port})
	if err != nil {
		t.Fatalf("marshal mobile.json: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write mobile.json: %v", err)
	}
}

func readMobileFile(t *testing.T, path string) struct {
	Enabled bool            `json:"enabled"`
	Port    int             `json:"port"`
	Devices []remote.Device `json:"devices"`
} {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read mobile.json: %v", err)
	}
	var cfg struct {
		Enabled bool            `json:"enabled"`
		Port    int             `json:"port"`
		Devices []remote.Device `json:"devices"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mobile.json: %v", err)
	}
	return cfg
}

// lockedBuffer lets the run test watch stderr while the command writes it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForText(t *testing.T, b *lockedBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in stderr; got %q", want, b.String())
}

func tempHostPaths(t *testing.T) (settings, mobile string) {
	t.Helper()
	dir := t.TempDir()
	settings = filepath.Join(dir, "settings.json")
	mobile = filepath.Join(dir, "mobile.json")
	t.Setenv("JIJM_SETTINGS", settings)
	t.Setenv("JIJM_MOBILE", mobile)
	// A missing override keeps the tests from spawning an installed hc.
	t.Setenv("JIJM_HC", filepath.Join(dir, "missing-hc"))
	return settings, mobile
}

// TestPairPrintsOneURIAndStatusReportsIt is the CLI pairing contract: pair
// enables a disabled listener, prints exactly one parseable URI, persists
// the device, and status reports what was paired.
func TestPairPrintsOneURIAndStatusReportsIt(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"pair", "--settings", settings, "--mobile", mobile, "--name", "iPhone",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("pair exit = %d, stderr = %q", code, stderr.String())
	}

	uri := strings.TrimSpace(stdout.String())
	if uri == "" {
		t.Fatalf("pair printed no URI; stderr = %q", stderr.String())
	}
	if strings.ContainsAny(uri, " \t\n") {
		t.Fatalf("stdout is not exactly one URI: %q", uri)
	}
	pairing, err := remote.ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse printed pairing uri: %v", err)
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

	cfg := readMobileFile(t, mobile)
	if !cfg.Enabled {
		t.Fatalf("mobile.json enabled = false after pair")
	}
	if cfg.Port != port {
		t.Fatalf("mobile.json port = %d, want %d", cfg.Port, port)
	}
	if len(cfg.Devices) != 1 || cfg.Devices[0].Name != "iPhone" {
		t.Fatalf("mobile.json devices = %+v, want one iPhone", cfg.Devices)
	}
	if !bytes.Equal(cfg.Devices[0].PSK, pairing.PSK) {
		t.Fatalf("mobile.json psk does not match the printed URI")
	}

	stdout.Reset()
	stderr.Reset()
	code = run(context.Background(), []string{
		"status", "--settings", settings, "--mobile", mobile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status exit = %d, stderr = %q", code, stderr.String())
	}
	text := stdout.String()
	for _, want := range []string{"enabled: true", fmt.Sprintf("port: %d", port), "iPhone"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status output %q does not contain %q", text, want)
		}
	}
	if strings.Contains(text, "psk") || strings.Contains(text, uri) {
		t.Fatalf("status leaked the pairing URI or psk: %q", text)
	}
}

// TestStatusWithoutConfigIsQuiet checks a fresh install reports defaults
// without binding a port.
func TestStatusWithoutConfigIsQuiet(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"status", "--settings", settings, "--mobile", mobile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status exit = %d, stderr = %q", code, stderr.String())
	}
	text := stdout.String()
	for _, want := range []string{"enabled: false", fmt.Sprintf("port: %d", remote.DefaultPort), "listening: false"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status output %q does not contain %q", text, want)
		}
	}
	if !strings.Contains(text, "devices: 0") {
		t.Fatalf("fresh status output %q does not report zero devices", text)
	}
}

// TestRunExitsOnCancel checks the default host command reports its listener
// and exits 0 when the signal context ends, releasing the port.
func TestRunExitsOnCancel(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, true, port)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"run", "--settings", settings, "--mobile", mobile}, &stdout, &stderr)
	}()

	waitForText(t, &stderr, "listening on UDP")
	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit = %d, stderr = %q", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("run did not exit after cancel; stderr = %q", stderr.String())
	}

	text := stderr.String()
	if !strings.Contains(text, fmt.Sprintf(":%d", port)) {
		t.Fatalf("run status line %q does not name port %d", text, port)
	}
	if !strings.Contains(text, "0 paired") {
		t.Fatalf("run status line %q does not name the paired count", text)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		t.Fatalf("port %d still bound after run exited: %v", port, err)
	}
	_ = conn.Close()
}

// TestRunIsTheDefaultCommand checks "jijm-host --settings ..." without a
// subcommand takes the run path.
func TestRunIsTheDefaultCommand(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"--settings", settings, "--mobile", mobile}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("default run exit = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "not listening") {
		t.Fatalf("default run status = %q, want it to say not listening", stderr.String())
	}
}
