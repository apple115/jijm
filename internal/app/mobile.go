package app

import (
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

var truncateUTF8 = mobilehost.TruncateUTF8

func remoteChatStatus(c *chatState, runs []Run) (string, bool) {
	pending := c.itemFacts().hasPending
	return core.ChatActivity(c.meta.ID, runs, c.sending || c.orchWorking, pending), pending
}

// mobilePairingState is the pairing modal's state. The URI contains the
// device PSK, so it is never logged, notified, or persisted by the GUI.
type mobilePairingState struct {
	open       bool
	deviceName string
	deviceID   string
	uri        string
	mobilePairingQRState
	// resetOpen shows the destructive confirmation for removing every
	// device; the old two-click label was too easy to miss.
	resetOpen bool
	err       string
}

func (a *App) setMobileEnabled(on bool) error {
	return a.changeLocalMobile(remote.LocalMobileRequest{Action: "enabled", Enabled: &on}, func(msg string) {
		a.settingsForm.mobileErr = msg
	})
}

func (a *App) setMobilePort(port int) error {
	if err := validateMobilePort(port); err != nil {
		return err
	}
	return a.changeLocalMobile(remote.LocalMobileRequest{Action: "port", Port: port}, func(msg string) {
		a.settingsForm.mobileErr = msg
	})
}

func (a *App) setMobileRelayURL(raw string) error {
	return a.changeLocalMobile(remote.LocalMobileRequest{Action: "relay.url", URL: raw}, func(msg string) {
		a.settingsForm.mobileRelayErr = msg
	})
}

func (a *App) setMobileRelayEnabled(on bool) error {
	return a.changeLocalMobile(remote.LocalMobileRequest{Action: "relay.enabled", Enabled: &on}, func(msg string) {
		a.settingsForm.mobileRelayErr = msg
	})
}

func (a *App) regenerateMobileRelayRoom() error {
	return a.changeLocalMobile(remote.LocalMobileRequest{Action: "relay.regenerate"}, func(msg string) {
		a.settingsForm.mobileRelayErr = msg
	})
}

func validateMobilePort(port int) error { return mobilehost.ValidatePort(port) }

func (a *App) mobileListening() bool { return a.localMobile.state.Listening }

func (a *App) mobileConnectedCount() int { return a.localMobile.state.Connected }

// mobileLastSeenLabel is the device list's quiet last-seen cell.
func mobileLastSeenLabel(ms int64) string {
	if ms <= 0 {
		return "未连接"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}

// openMobilePairing shows the pairing modal. With an existing device it
// reuses the last one so the QR is shown immediately; otherwise the person
// presses 新建设备 to create the first one.
func (a *App) openMobilePairing() {
	p := &a.mobilePairing
	p.open = true
	if strings.TrimSpace(p.deviceName) == "" {
		p.deviceName = "iPhone"
	}
	p.resetOpen = false
	p.err = ""
	p.uri = ""
	p.clearQR()
	devices := a.localMobile.state.Devices
	if a.mobileListening() && len(devices) > 0 {
		_ = a.requestLocalPairing(remote.LocalMobileRequest{Action: "pair", DeviceID: devices[len(devices)-1].ID})
	} else {
		a.refreshLocalMobile()
	}
}

// newMobileDevice creates the device that the current QR will pair. The
// local host records the device before the phone connects, so the PSK in the
// URI is already trusted.
func (a *App) newMobileDevice() error {
	return a.requestLocalPairing(remote.LocalMobileRequest{Action: "pair", Name: a.mobilePairing.deviceName})
}

// removeMobileDevice forgets one paired phone; the local host closes its live
// connections immediately.
func (a *App) removeMobileDevice(id string) error {
	return a.requestLocalPairing(remote.LocalMobileRequest{Action: "remove", DeviceID: id})
}

// resetMobilePairing removes every device. The modal asks for confirmation
// before calling this.
func (a *App) resetMobilePairing() {
	if a.requestLocalPairing(remote.LocalMobileRequest{Action: "reset"}) == nil {
		a.mobilePairing.resetOpen = false
	}
}
