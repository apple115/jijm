package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"jijm/internal/remote"
)

// headlessNoticeSink turns the app's notices into log lines. A window drains
// a.notices through its toast row; a headless host has no frame, so notices
// written to the queue would be invisible and grow without bound.
type headlessNoticeSink struct {
	mu     sync.Mutex
	writer io.Writer
}

// SetHeadlessNoticeWriter sends notices to w, prefixed "jijm-host: ", instead
// of the window's notice queue. Call it before StartHeadless.
func (a *App) SetHeadlessNoticeWriter(w io.Writer) {
	a.headlessNotices.mu.Lock()
	a.headlessNotices.writer = w
	a.headlessNotices.mu.Unlock()
}

// write reports whether this sink consumed the notice.
func (n *headlessNoticeSink) write(text string, isErr bool) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.writer == nil {
		return false
	}
	if isErr {
		fmt.Fprintf(n.writer, "jijm-host: error: %s\n", text)
	} else {
		fmt.Fprintf(n.writer, "jijm-host: %s\n", text)
	}
	return true
}

// headlessQueueSize bounds the work waiting for the headless executor. The
// window's Update queue is unbounded, but a headless host has no frame to
// drain it and a bounded queue makes a runaway producer visible instead of
// growing without limit.
const headlessQueueSize = 1024

// MobileDeviceState is one paired phone as the headless CLI reports it.
// LastSeen is zero for a device that has never completed a handshake.
type MobileDeviceState struct {
	Name     string
	LastSeen time.Time
}

// MobileState is the headless view of the mobile listener: the persisted
// switch and port, whether this process is bound, and the paired devices.
type MobileState struct {
	Enabled   bool
	Port      int
	Listening bool
	Addr      string
	LastError string
	Devices   []MobileDeviceState
}

// StartHeadless runs the app core with no window. The window normally owns
// the UI thread that submit posts to; here a single goroutine runs those
// callbacks in order, so hc events, document reads and the mobile publish
// tick still reach the state. Stop ends that goroutine.
func (a *App) StartHeadless(parent context.Context) {
	if a.headlessStop != nil || a.hc != nil {
		return
	}
	if a.post != nil || a.win != nil {
		// A test installed its own poster, or a window is attached: the
		// normal submit path already works.
		a.Start(parent)
		return
	}

	queue := make(chan func(), headlessQueueSize)
	stop := make(chan struct{})
	done := make(chan struct{})
	a.headlessStop = stop
	a.headlessDone = done
	a.headlessOwnsPost = true
	a.post = func(fn func()) {
		if fn == nil {
			return
		}
		select {
		case queue <- fn:
		case <-stop:
			// The executor already stopped. Run inline so a caller waiting
			// on this callback (onStateLoop) is not stranded.
			fn()
		}
	}

	// Start before the loop runs: its synchronous setup owns the state and
	// must not race with callbacks queued during it.
	a.Start(parent)
	go a.runHeadlessLoop(queue, stop, done)
}

// runHeadlessLoop is the stand-in for the window's UI thread.
func (a *App) runHeadlessLoop(queue <-chan func(), stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	for {
		select {
		case <-stop:
			return
		default:
		}
		select {
		case <-stop:
			return
		case fn := <-queue:
			fn()
		}
	}
}

// stopHeadless ends the executor and waits for the callback in flight.
// Queued callbacks are abandoned: Stop is closing what they would touch.
func (a *App) stopHeadless() {
	stop := a.headlessStop
	if stop == nil {
		return
	}
	done := a.headlessDone
	a.headlessStop = nil
	a.headlessDone = nil
	close(stop)
	if done != nil {
		<-done
	}
	if a.headlessOwnsPost {
		a.post = nil
		a.headlessOwnsPost = false
	}
}

// onStateLoop runs fn where the app state is owned. With a headless executor
// it queues and waits; otherwise the caller already runs on the UI thread
// (or is the only user of a not-yet-started App) and fn runs directly.
func (a *App) onStateLoop(fn func()) {
	if a.post == nil {
		fn()
		return
	}
	done := make(chan struct{})
	a.post(func() {
		defer close(done)
		fn()
	})
	<-done
}

// MobileState reports the listener and paired devices without starting it.
// A stopped app still reports the persisted switch and port.
func (a *App) MobileState() MobileState {
	var state MobileState
	a.onStateLoop(func() { state = a.mobileState() })
	return state
}

func (a *App) mobileState() MobileState {
	a.loadMobileConfig()
	state := MobileState{
		Enabled:   a.mobile.Enabled,
		Port:      a.mobile.Port,
		Listening: a.mobileServer != nil,
		LastError: a.mobileLastError,
	}
	if state.Port == 0 {
		state.Port = remote.DefaultPort
	}
	devices := a.mobile.Devices
	if a.mobileServer != nil {
		// The listener's copy carries a handshake's LastSeen before the
		// next publish tick persists it.
		devices = a.mobileServer.Devices()
		if addr := a.mobileAddr(); addr != "" {
			state.Addr = addr
		}
	}
	if state.Listening && state.Addr == "" {
		state.Addr = fmt.Sprintf(":%d", state.Port)
	}
	for _, device := range devices {
		out := MobileDeviceState{Name: device.Name}
		if device.LastSeen > 0 {
			out.LastSeen = time.UnixMilli(device.LastSeen)
		}
		state.Devices = append(state.Devices, out)
	}
	return state
}

// mobileAddr reports the bound UDP address when the listener exposes one.
// The interface stays small for the test fake, which has no address.
func (a *App) mobileAddr() string {
	if server, ok := a.mobileServer.(interface{ Addr() net.Addr }); ok {
		if addr := server.Addr(); addr != nil {
			return addr.String()
		}
	}
	return ""
}

// errPairingConfigBusy refuses pairing while another jijm owns the config
// directory. Its whole-config save would otherwise overwrite the device this
// process just added, and its running listener would never accept it.
var errPairingConfigBusy = errors.New("另一个 jijm 进程正在使用这个配置目录；先退出它再配对")

// CreatePairingDevice enables mobile access when it is off, pairs a new
// device and returns its jijm://pair URI. The URI is the only place the
// device PSK is ever printed; the caller must not log it.
func (a *App) CreatePairingDevice(name string) (string, error) {
	var uri string
	var err error
	a.onStateLoop(func() { uri, err = a.createPairingDevice(name) })
	return uri, err
}

func (a *App) createPairingDevice(name string) (string, error) {
	a.loadMobileConfig()
	name = strings.TrimSpace(name)
	if name == "" {
		name = "iPhone"
	}
	if err := a.acquirePairingLock(); err != nil {
		return "", err
	}
	device, err := remote.NewDevice(name)
	if err != nil {
		return "", err
	}
	hosts := a.mobileHosts()
	var uri string
	if a.mobileServer != nil {
		// A running listener owns the certificate and the device list; give
		// it the new device so it accepts the first handshake.
		a.mobile.Devices = append(a.mobile.Devices, device)
		a.mobileServer.SetDevices(a.mobile.Devices)
		if err := a.saveMobileConfig(); err != nil {
			a.mobile.Devices = a.mobile.Devices[:len(a.mobile.Devices)-1]
			a.mobileServer.SetDevices(a.mobile.Devices)
			return "", err
		}
		uri, err = a.mobileServer.PairingURI(device.ID, device.Name, hosts)
		if err != nil {
			return "", err
		}
	} else {
		// Pairing must not bind the port: another jijm (usually the desktop
		// app) may already hold it, which is exactly when a headless pair is
		// useful. The URI only needs the persisted certificate and port, and
		// the relay settings when they are complete.
		cfg := a.mobile
		if cfg.Port == 0 {
			cfg.Port = remote.DefaultPort
		}
		if cfg.CertPEM == "" || cfg.KeyPEM == "" {
			certPEM, keyPEM, err := remote.GenerateCertificate()
			if err != nil {
				return "", err
			}
			cfg.CertPEM, cfg.KeyPEM = string(certPEM), string(keyPEM)
		}
		fingerprint, err := remote.CertificateFingerprint([]byte(cfg.CertPEM))
		if err != nil {
			return "", err
		}
		cfg.Enabled = true
		cfg.Devices = append(cfg.Devices, device)
		a.mobile = cfg
		if err := a.saveMobileConfig(); err != nil {
			a.mobile.Devices = a.mobile.Devices[:len(a.mobile.Devices)-1]
			return "", err
		}
		relayURL, room := "", ""
		if cfg.Relay.Enabled && cfg.Relay.URL != "" && cfg.Relay.Room != "" {
			relayURL, room = cfg.Relay.URL, cfg.Relay.Room
		}
		uri, err = remote.PairingURI(remote.Pairing{
			Version:         remote.ProtocolVersion,
			DeviceID:        device.ID,
			DeviceName:      device.Name,
			CertFingerprint: fingerprint,
			PSK:             device.PSK,
			Port:            cfg.Port,
			Hosts:           hosts,
			Relay:           relayURL,
			Room:            room,
		})
		if err != nil {
			return "", err
		}
	}
	// Keep the pairing modal's selection consistent if this App is also
	// driven by a window. No QR is built: the CLI prints the URI.
	a.mobilePairing.deviceID = device.ID
	a.mobilePairing.uri = uri
	a.mobilePairing.err = ""
	return uri, nil
}

// acquirePairingLock makes pairing exclusive with any running jijm that owns
// this config directory. A started app already holds the docs lock through
// localDocs, so its own pairing needs nothing here; a bare `pair` process
// takes the lock itself and keeps it until Stop.
func (a *App) acquirePairingLock() error {
	if a.pairingLock != nil || a.localDocs != nil {
		return nil
	}
	dir := localDocsDir()
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := lockLocalDocs(dir)
	if err != nil {
		if errors.Is(err, errLocalDocsLocked) {
			return errPairingConfigBusy
		}
		return err
	}
	a.pairingLock = lock
	return nil
}
