package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/remote"
)

// fakeMobileServer records the lifecycle calls the app makes. The real
// server is replaced through newMobileServer, so no socket is bound.
type fakeMobileServer struct {
	mu            sync.Mutex
	cfg           remote.Config
	devices       []remote.Device
	started       int
	startAttempts int
	stopped       int
	published     int
	startErr      error
	notices       []fakeMobileNotice
}

type fakeMobileNotice struct {
	text    string
	isError bool
}

func (f *fakeMobileServer) Start() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startAttempts++
	if f.startErr != nil {
		return f.startErr
	}
	f.started++
	return nil
}

// setStartErr lets a test fail or recover Start between retry attempts.
func (f *fakeMobileServer) setStartErr(err error) {
	f.mu.Lock()
	f.startErr = err
	f.mu.Unlock()
}

// startCounts reports every Start call and how many of them succeeded.
func (f *fakeMobileServer) startCounts() (attempts, started int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.startAttempts, f.started
}

func (f *fakeMobileServer) Stop() {
	f.mu.Lock()
	f.stopped++
	f.mu.Unlock()
}

func (f *fakeMobileServer) Publish() {
	f.mu.Lock()
	f.published++
	f.mu.Unlock()
}

func (f *fakeMobileServer) Connected() int { return 0 }

func (f *fakeMobileServer) Notice(text string, isError bool) {
	f.mu.Lock()
	f.notices = append(f.notices, fakeMobileNotice{text: text, isError: isError})
	f.mu.Unlock()
}

func (f *fakeMobileServer) noticeCalls() []fakeMobileNotice {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeMobileNotice(nil), f.notices...)
}

func (f *fakeMobileServer) SetDevices(devices []remote.Device) {
	f.mu.Lock()
	f.devices = append([]remote.Device(nil), devices...)
	f.mu.Unlock()
}

func (f *fakeMobileServer) Devices() []remote.Device {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remote.Device(nil), f.devices...)
}

func (f *fakeMobileServer) PairingURI(deviceID, deviceName string, hosts []string) (string, error) {
	f.mu.Lock()
	cfg := f.cfg
	var device remote.Device
	found := false
	for _, d := range f.devices {
		if d.ID == deviceID {
			device, found = d, true
			break
		}
	}
	f.mu.Unlock()
	if !found {
		return "", errors.New("fake: unknown device")
	}
	return remote.PairingURI(remote.Pairing{
		Version:         remote.ProtocolVersion,
		DeviceID:        deviceID,
		DeviceName:      deviceName,
		CertFingerprint: strings.Repeat("ab", 32),
		PSK:             device.PSK,
		Port:            cfg.Port,
		Hosts:           hosts,
		Relay:           cfg.RelayURL,
		Room:            cfg.Room,
		WorkspaceID:     cfg.WorkspaceID,
		HostID:          cfg.HostID,
		HostKind:        cfg.HostKind,
	})
}

// ServeStream is never used: the fake relay records the callback instead of
// running the real handshake.
func (f *fakeMobileServer) ServeStream(stream remote.StreamConn, remoteAddr string, closeFn func()) {
	if closeFn != nil {
		closeFn()
	}
}

// SetRelay mirrors remote.Server.SetRelay so config changes reach pairing
// links and hello events without restarting the listener.
func (f *fakeMobileServer) SetRelay(relayURL, room string) {
	f.mu.Lock()
	f.cfg.RelayURL = relayURL
	f.cfg.Room = room
	f.mu.Unlock()
}

func installFakeMobileServer(t *testing.T, f *fakeMobileServer) {
	t.Helper()
	old := newMobileServer
	t.Cleanup(func() { newMobileServer = old })
	newMobileServer = func(cfg remote.Config, backend remote.Backend, post func(func())) mobileServerAPI {
		f.mu.Lock()
		f.cfg = cfg
		f.devices = append([]remote.Device(nil), cfg.Devices...)
		f.mu.Unlock()
		return f
	}
}

func fakeServerSnapshot(f *fakeMobileServer) (remote.Config, int, int, []remote.Device) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg, f.started, f.stopped, append([]remote.Device(nil), f.devices...)
}

// mobileConfigFile points both settings and mobile.json at a fresh temp
// directory and returns the mobile.json path.
func mobileConfigFile(t *testing.T) string {
	t.Helper()
	path := settingsFile(t)
	return filepath.Join(filepath.Dir(path), "mobile.json")
}

func readMobileConfigFile(t *testing.T, path string) mobileConfig {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read mobile.json: %v", err)
	}
	var cfg mobileConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mobile.json: %v", err)
	}
	return cfg
}

// writeEnabledMobileConfig writes mobile.json the way a previous run leaves
// it, with a certificate so the restore path only has to bind.
func writeEnabledMobileConfig(t *testing.T, path string, port int) []byte {
	t.Helper()
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("generate certificate: %v", err)
	}
	raw, err := json.Marshal(mobileConfig{
		Enabled: true, Port: port, CertPEM: string(certPEM), KeyPEM: string(keyPEM),
	})
	if err != nil {
		t.Fatalf("marshal mobile.json: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write mobile.json: %v", err)
	}
	return certPEM
}

// shrinkMobileRestoreDelays shortens the launch retry backoff for a test and
// restores the real schedule afterwards.
func shrinkMobileRestoreDelays(t *testing.T, delays []time.Duration) {
	t.Helper()
	old := mobileRestoreDelays
	mobileRestoreDelays = delays
	t.Cleanup(func() { mobileRestoreDelays = old })
}

// mobilePostQueue installs the UI-thread dispatcher the retry timer posts
// through, so the test controls when each attempt runs.
func mobilePostQueue(a *App) <-chan func() {
	posts := make(chan func(), 16)
	a.post = func(fn func()) { posts <- fn }
	return posts
}

// runMobilePost runs one queued UI callback, so retry state is only touched
// on the test goroutine.
func runMobilePost(t *testing.T, posts <-chan func()) {
	t.Helper()
	select {
	case fn := <-posts:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for a restore retry")
	}
}

func TestMobileEnableWritesConfigAndStarts(t *testing.T) {
	path := mobileConfigFile(t)
	fake := &fakeMobileServer{}
	installFakeMobileServer(t, fake)

	a := New("")
	a.mobileHost.Config.Port = remote.DefaultPort
	if err := a.setMobileEnabled(true); err != nil {
		t.Fatalf("enable mobile: %v", err)
	}
	t.Cleanup(func() { a.stopMobile() })

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat mobile.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("mobile.json mode = %#o, want 0600", perm)
	}
	cfg := readMobileConfigFile(t, path)
	if !cfg.Enabled {
		t.Fatalf("mobile.json enabled = false, want true")
	}
	if cfg.Port != remote.DefaultPort {
		t.Fatalf("mobile.json port = %d, want %d", cfg.Port, remote.DefaultPort)
	}
	if cfg.CertPEM == "" || cfg.KeyPEM == "" {
		t.Fatalf("mobile.json has no certificate: %+v", cfg)
	}

	fcfg, started, _, _ := fakeServerSnapshot(fake)
	if started != 1 {
		t.Fatalf("server starts = %d, want 1", started)
	}
	if fcfg.Port != remote.DefaultPort || len(fcfg.CertPEM) == 0 {
		t.Fatalf("server config = %+v", fcfg)
	}

	if err := a.setMobileEnabled(false); err != nil {
		t.Fatalf("disable mobile: %v", err)
	}
	_, _, stopped, _ := fakeServerSnapshot(fake)
	if stopped != 1 {
		t.Fatalf("server stops = %d, want 1", stopped)
	}
	if a.mobileHost.Server != nil {
		t.Fatalf("server still installed after disable")
	}
	cfg = readMobileConfigFile(t, path)
	if cfg.Enabled {
		t.Fatalf("mobile.json enabled = true after disable")
	}
}

func TestMobilePortLockedWithPairedDevices(t *testing.T) {
	mobileConfigFile(t)
	fake := &fakeMobileServer{}
	installFakeMobileServer(t, fake)

	a := New("")
	a.mobileHost.Config = mobileConfig{
		Port:    remote.DefaultPort,
		Devices: []remote.Device{{ID: "dev-1", Name: "iPhone", PSK: bytes.Repeat([]byte{7}, remote.PSKSize)}},
	}
	if err := a.setMobileEnabled(true); err != nil {
		t.Fatalf("enable mobile: %v", err)
	}
	t.Cleanup(func() { a.stopMobile() })

	if err := a.setMobilePort(47999); err == nil {
		t.Fatalf("port change with paired devices was accepted")
	}
	if a.mobileHost.Config.Port != remote.DefaultPort {
		t.Fatalf("port = %d after refused change, want %d", a.mobileHost.Config.Port, remote.DefaultPort)
	}

	if err := a.removeMobileDevice("dev-1"); err != nil {
		t.Fatalf("remove device: %v", err)
	}
	if err := a.setMobilePort(47999); err != nil {
		t.Fatalf("port change without devices: %v", err)
	}
	if a.mobileHost.Config.Port != 47999 {
		t.Fatalf("port = %d, want 47999", a.mobileHost.Config.Port)
	}
	fcfg, started, stopped, _ := fakeServerSnapshot(fake)
	if started != 2 || stopped != 1 {
		t.Fatalf("restart on port change: starts=%d stops=%d, want 2/1", started, stopped)
	}
	if fcfg.Port != 47999 {
		t.Fatalf("server port = %d, want 47999", fcfg.Port)
	}

	for _, bad := range []int{80, 70000} {
		if err := a.setMobilePort(bad); err == nil {
			t.Fatalf("port %d was accepted", bad)
		}
	}
}

func TestMobilePairingCreatesDeviceAndURI(t *testing.T) {
	path := mobileConfigFile(t)
	fake := &fakeMobileServer{}
	installFakeMobileServer(t, fake)

	a := New("")
	if err := a.setMobileEnabled(true); err != nil {
		t.Fatalf("enable mobile: %v", err)
	}
	t.Cleanup(func() { a.stopMobile() })

	a.openMobilePairing()
	if !a.mobilePairing.open {
		t.Fatalf("pairing dialog did not open")
	}
	if err := a.newMobileDevice(); err != nil {
		t.Fatalf("new device: %v", err)
	}
	if len(a.mobileHost.Config.Devices) != 1 {
		t.Fatalf("devices = %+v, want one", a.mobileHost.Config.Devices)
	}
	device := a.mobileHost.Config.Devices[0]
	if device.ID == "" || len(device.PSK) != remote.PSKSize {
		t.Fatalf("device = %+v", device)
	}
	if a.mobilePairing.uri == "" || a.mobilePairing.qr == nil {
		t.Fatalf("pairing has no uri/qr: uri=%q qr=%v err=%q listening=%v deviceID=%q",
			a.mobilePairing.uri, a.mobilePairing.qr, a.mobilePairing.err,
			a.mobileHost.Server != nil, a.mobilePairing.deviceID)
	}

	pairing, err := remote.ParsePairingURI(a.mobilePairing.uri)
	if err != nil {
		t.Fatalf("parse pairing uri: %v", err)
	}
	if pairing.DeviceID != device.ID {
		t.Fatalf("pairing device id = %q, want %q", pairing.DeviceID, device.ID)
	}
	if pairing.Port != a.mobileHost.Config.Port {
		t.Fatalf("pairing port = %d, want %d", pairing.Port, a.mobileHost.Config.Port)
	}
	if !bytes.Equal(pairing.PSK, device.PSK) {
		t.Fatalf("pairing psk does not match the device psk")
	}
	if len(pairing.CertFingerprint) != 64 {
		t.Fatalf("pairing fingerprint = %q, want 64 hex characters", pairing.CertFingerprint)
	}
	if len(pairing.Hosts) == 0 || pairing.Hosts[len(pairing.Hosts)-1] != "127.0.0.1" {
		t.Fatalf("pairing hosts = %v, want 127.0.0.1 last", pairing.Hosts)
	}

	cfg := readMobileConfigFile(t, path)
	if len(cfg.Devices) != 1 || cfg.Devices[0].ID != device.ID {
		t.Fatalf("mobile.json devices = %+v", cfg.Devices)
	}
	if got := fake.Devices(); len(got) != 1 || got[0].ID != device.ID {
		t.Fatalf("server devices = %+v", got)
	}

	if err := a.removeMobileDevice(device.ID); err != nil {
		t.Fatalf("remove device: %v", err)
	}
	if len(a.mobileHost.Config.Devices) != 0 || len(fake.Devices()) != 0 {
		t.Fatalf("devices after remove: app=%+v server=%+v", a.mobileHost.Config.Devices, fake.Devices())
	}
	if cfg := readMobileConfigFile(t, path); len(cfg.Devices) != 0 {
		t.Fatalf("mobile.json devices after remove = %+v", cfg.Devices)
	}

	if err := a.newMobileDevice(); err != nil {
		t.Fatalf("new device after remove: %v", err)
	}
	a.resetMobilePairing()
	if len(a.mobileHost.Config.Devices) != 0 || len(fake.Devices()) != 0 {
		t.Fatalf("devices after reset: app=%+v server=%+v", a.mobileHost.Config.Devices, fake.Devices())
	}
	if a.mobilePairing.uri != "" || a.mobilePairing.qr != nil {
		t.Fatalf("pairing state after reset: uri=%q qr=%v", a.mobilePairing.uri, a.mobilePairing.qr)
	}
	if cfg := readMobileConfigFile(t, path); len(cfg.Devices) != 0 {
		t.Fatalf("mobile.json devices after reset = %+v", cfg.Devices)
	}
}

func TestMobileLaunchAutoStartsWhenEnabled(t *testing.T) {
	path := mobileConfigFile(t)
	const port = 47901
	certPEM := writeEnabledMobileConfig(t, path, port)

	fake := &fakeMobileServer{}
	installFakeMobileServer(t, fake)
	a := New("")
	a.loadMobileConfig()
	if !a.mobileHost.Config.Enabled || a.mobileHost.Config.Port != port || a.mobileHost.Config.CertPEM == "" {
		t.Fatalf("loaded config = %+v", a.mobileHost.Config)
	}
	a.startMobileIfEnabled()
	t.Cleanup(func() { a.stopMobile() })
	cfg, started, _, _ := fakeServerSnapshot(fake)
	if started != 1 {
		t.Fatalf("server starts = %d, want 1", started)
	}
	if cfg.Port != port || string(cfg.CertPEM) != string(certPEM) {
		t.Fatalf("server config port=%d", cfg.Port)
	}
}

// TestMobileLaunchRetrySucceedsAfterBindFailure reproduces the launch race:
// the previous jijm still holds the UDP port for a moment, so the first bind
// fails but the next attempt succeeds.
func TestMobileLaunchRetrySucceedsAfterBindFailure(t *testing.T) {
	shrinkMobileRestoreDelays(t, []time.Duration{time.Millisecond})
	path := mobileConfigFile(t)
	writeEnabledMobileConfig(t, path, 47902)
	fake := &fakeMobileServer{startErr: errors.New("listen udp :47800: bind: address already in use")}
	installFakeMobileServer(t, fake)

	a := New("")
	posts := mobilePostQueue(a)
	t.Cleanup(func() { a.stopMobile() })
	a.loadMobileConfig()
	a.startMobileIfEnabled()

	if !a.mobileHost.Config.Enabled || a.mobileHost.Server != nil {
		t.Fatalf("after the failed first bind: enabled=%v server=%v, want enabled with no server", a.mobileHost.Config.Enabled, a.mobileHost.Server)
	}
	if a.mobileHost.RestoreTimer == nil {
		t.Fatalf("a failed launch restore scheduled no retry")
	}
	if cfg := readMobileConfigFile(t, path); !cfg.Enabled {
		t.Fatalf("mobile.json disabled after a failed launch restore")
	}
	if attempts, started := fake.startCounts(); attempts != 1 || started != 0 {
		t.Fatalf("after the first failure: attempts=%d started=%d, want 1/0", attempts, started)
	}

	// A repeated launch restore while the retry is pending must not stack
	// another attempt.
	a.startMobileIfEnabled()
	if attempts, _ := fake.startCounts(); attempts != 1 {
		t.Fatalf("repeated launch restore stacked an attempt: attempts=%d", attempts)
	}

	fake.setStartErr(nil)
	runMobilePost(t, posts)

	if attempts, started := fake.startCounts(); attempts != 2 || started != 1 {
		t.Fatalf("after the retry: attempts=%d started=%d, want 2/1", attempts, started)
	}
	if !a.mobileHost.Config.Enabled || a.mobileHost.Server == nil {
		t.Fatalf("retry success left enabled=%v server=%v", a.mobileHost.Config.Enabled, a.mobileHost.Server)
	}
	if cfg := readMobileConfigFile(t, path); !cfg.Enabled {
		t.Fatalf("mobile.json disabled after the retry succeeded")
	}
	if a.mobileHost.RestoreTimer != nil || a.mobileHost.RestoreAttempts != 0 {
		t.Fatalf("retry state after success: timer=%v attempts=%d", a.mobileHost.RestoreTimer, a.mobileHost.RestoreAttempts)
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "移动端监听失败：") {
		t.Fatalf("notices = %+v, want one first-failure notice", a.notices)
	}
}

// TestMobileLaunchRetryCanceledByDisable disables mobile while a retry
// callback is already in flight; the generation check must drop it and no
// later timer may resurrect the listener.
func TestMobileLaunchRetryCanceledByDisable(t *testing.T) {
	shrinkMobileRestoreDelays(t, []time.Duration{5 * time.Millisecond})
	path := mobileConfigFile(t)
	writeEnabledMobileConfig(t, path, 47903)
	fake := &fakeMobileServer{startErr: errors.New("address already in use")}
	installFakeMobileServer(t, fake)

	a := New("")
	posts := mobilePostQueue(a)
	t.Cleanup(func() { a.stopMobile() })
	a.loadMobileConfig()
	a.startMobileIfEnabled()
	if attempts, _ := fake.startCounts(); attempts != 1 {
		t.Fatalf("launch attempts = %d, want 1", attempts)
	}

	// Wait for the timer to post its attempt, then disable before running it.
	var inFlight func()
	select {
	case inFlight = <-posts:
	case <-time.After(2 * time.Second):
		t.Fatalf("the retry timer never fired")
	}
	if err := a.setMobileEnabled(false); err != nil {
		t.Fatalf("disable mobile: %v", err)
	}
	inFlight()

	if a.mobileHost.RestoreTimer != nil || a.mobileHost.RestoreAttempts != 0 {
		t.Fatalf("disable left retry state: timer=%v attempts=%d", a.mobileHost.RestoreTimer, a.mobileHost.RestoreAttempts)
	}
	select {
	case fn := <-posts:
		fn()
		t.Fatalf("a disabled listener ran another retry")
	default:
	}
	if attempts, started := fake.startCounts(); attempts != 1 || started != 0 {
		t.Fatalf("after disabling: attempts=%d started=%d, want 1/0", attempts, started)
	}
	if a.mobileHost.Server != nil || a.mobileHost.Config.Enabled {
		t.Fatalf("disabled listener resurrected: server=%v enabled=%v", a.mobileHost.Server, a.mobileHost.Config.Enabled)
	}
	if cfg := readMobileConfigFile(t, path); cfg.Enabled {
		t.Fatalf("mobile.json enabled = true after disabling")
	}
}

// TestMobileLaunchRetryStopsAfterBudget keeps the bind failing: the launch
// attempt plus one retry per backoff step run, then the episode ends with the
// switch still on for the next launch and only the first failure announced.
func TestMobileLaunchRetryStopsAfterBudget(t *testing.T) {
	delays := []time.Duration{time.Millisecond, time.Millisecond}
	shrinkMobileRestoreDelays(t, delays)
	path := mobileConfigFile(t)
	writeEnabledMobileConfig(t, path, 47904)
	fake := &fakeMobileServer{startErr: errors.New("listen udp :47800: bind: address already in use")}
	installFakeMobileServer(t, fake)

	a := New("")
	posts := mobilePostQueue(a)
	t.Cleanup(func() { a.stopMobile() })
	a.loadMobileConfig()
	a.startMobileIfEnabled()

	const launch = 1
	for i := 0; i < len(delays); i++ {
		runMobilePost(t, posts)
		attempts, started := fake.startCounts()
		if attempts != launch+i+1 || started != 0 {
			t.Fatalf("retry %d: attempts=%d started=%d, want %d/0", i+1, attempts, started, launch+i+1)
		}
		if i < len(delays)-1 && a.mobileHost.RestoreTimer == nil {
			t.Fatalf("retry %d scheduled no next attempt", i+1)
		}
	}

	if attempts, started := fake.startCounts(); attempts != launch+len(delays) || started != 0 {
		t.Fatalf("attempts=%d started=%d, want %d/0", attempts, started, launch+len(delays))
	}
	if a.mobileHost.RestoreTimer != nil || a.mobileHost.RestoreAttempts != len(delays) {
		t.Fatalf("exhausted retry state: timer=%v attempts=%d", a.mobileHost.RestoreTimer, a.mobileHost.RestoreAttempts)
	}
	if !a.mobileHost.Config.Enabled || a.mobileHost.Server != nil {
		t.Fatalf("after the budget: enabled=%v server=%v, want enabled with no server", a.mobileHost.Config.Enabled, a.mobileHost.Server)
	}
	if a.mobileHost.LastError == "" {
		t.Fatalf("the last bind error was not kept")
	}
	if cfg := readMobileConfigFile(t, path); !cfg.Enabled {
		t.Fatalf("mobile.json disabled after the retry budget")
	}
	if len(a.notices) != 1 || !strings.Contains(a.notices[0].text, "移动端监听失败：") {
		t.Fatalf("notices = %+v, want exactly one first-failure notice", a.notices)
	}
}

func TestMobileStartFailureKeepsDisabled(t *testing.T) {
	path := mobileConfigFile(t)
	fake := &fakeMobileServer{startErr: errors.New("address already in use")}
	installFakeMobileServer(t, fake)

	a := New("")
	if err := a.setMobileEnabled(true); err == nil {
		t.Fatalf("enable mobile succeeded despite a listen failure")
	}
	if a.mobileHost.Config.Enabled || a.mobileHost.Server != nil {
		t.Fatalf("app state after failed start: enabled=%v server=%v", a.mobileHost.Config.Enabled, a.mobileHost.Server)
	}
	if a.mobileHost.LastError == "" {
		t.Fatalf("failed start left no error for the settings row")
	}
	cfg := readMobileConfigFile(t, path)
	if cfg.Enabled {
		t.Fatalf("mobile.json enabled = true after failed start")
	}
}
