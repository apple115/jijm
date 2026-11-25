package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

func TestMobileChatCaptureResolvesAssistantImagesAfterCapture(t *testing.T) {
	a, c := mobileTestApp(t)
	dir := t.TempDir()
	c.items = []ChatItem{{
		ID: "reply", Kind: ChatAssistant, Text: "![first](missing.png) ![second](shot.png)",
		FileOrigin: chatFileOrigin{ChatID: c.meta.ID, Target: filesTarget{Root: dir}},
	}}
	snapshot, resolve, err := a.CaptureChat(c.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Items) != 1 || len(snapshot.Items[0].Images) != 0 || resolve == nil {
		t.Fatalf("captured items = %+v", snapshot.Items)
	}
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.items[0].Text = "replacement"
	resolve(snapshot.Items)
	refs := snapshot.Items[0].Images
	if len(refs) != 1 || refs[0] != (remote.ChatImageRef{Index: 1, Name: "shot.png", MediaType: "image/png"}) {
		t.Fatalf("resolved image refs = %+v", refs)
	}
}

func TestMobileInterruptFailureNotice(t *testing.T) {
	cases := []struct {
		name   string
		result hc.InterruptResult
		err    error
	}{
		{name: "error", err: errors.New("boom")},
		{name: "still working", result: hc.InterruptResult{Outcome: "still_working"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
			a, _, _ := workerTestApp(t, term)
			a.post = func(func()) {}
			mobile := &fakeMobileServer{}
			a.mobileHost.Server = mobile

			a.finishInterruptRun(a.runs[0].ID, term.Address, tc.result, tc.err)

			notices := mobile.noticeCalls()
			if len(notices) != 1 {
				t.Fatalf("notices = %d, want 1", len(notices))
			}
			if !notices[0].isError || notices[0].text == "" {
				t.Fatalf("notice = %+v, want a non-empty error", notices[0])
			}
		})
	}
}

func TestMobileInterruptBusyNotice(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, _, _ := workerTestApp(t, term)
	a.post = func(func()) {}
	mobile := &fakeMobileServer{}
	a.mobileHost.Server = mobile
	a.worker.busy = map[string]bool{a.runs[0].ID: true}

	if err := a.Interrupt(a.runs[0].ID); err != nil {
		t.Fatalf("busy interrupt returned %v", err)
	}
	notices := mobile.noticeCalls()
	if len(notices) != 1 || notices[0].text == "" {
		t.Fatalf("notices = %+v, want one explanation", notices)
	}
}

func TestMobilePairingRefreshRejectsExpiredPending(t *testing.T) {
	mobileConfigFile(t)
	device, err := remote.NewDevice("iPhone")
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	device.PairedAt = time.Now().Add(-remote.PendingPairingTTL - time.Minute).UnixMilli()

	fake := &fakeMobileServer{cfg: remote.Config{Port: remote.DefaultPort}, devices: []remote.Device{device}}
	a := New("")
	a.mobileHost.Config = mobileConfig{Port: remote.DefaultPort, Devices: []remote.Device{device}}
	a.mobileHost.Server = fake
	a.mobilePairing = mobilePairingState{open: true, deviceID: device.ID, deviceName: device.Name}

	a.refreshMobilePairing()

	if a.mobilePairing.err == "" {
		t.Fatal("expired pending device produced no pairing error")
	}
	if a.mobilePairing.uri != "" || a.mobilePairing.qr != nil {
		t.Fatalf("expired pending device kept a link: uri=%q qr=%v",
			a.mobilePairing.uri, a.mobilePairing.qr)
	}
}

func TestMobilePairingOpenPrunesExpiredPending(t *testing.T) {
	mobileConfigFile(t)
	device, err := remote.NewDevice("iPhone")
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	device.PairedAt = time.Now().Add(-remote.PendingPairingTTL - time.Minute).UnixMilli()

	fake := &fakeMobileServer{cfg: remote.Config{Port: remote.DefaultPort}, devices: []remote.Device{device}}
	a := New("")
	a.mobileHost.Config = mobileConfig{Port: remote.DefaultPort, Devices: []remote.Device{device}}
	a.mobileHost.Server = fake

	a.openMobilePairing()

	if len(a.mobileHost.Config.Devices) != 0 {
		t.Fatalf("devices after prune = %+v", a.mobileHost.Config.Devices)
	}
	if got := fake.Devices(); len(got) != 0 {
		t.Fatalf("server devices after prune = %+v", got)
	}
}

func TestMobileLastSeenPersists(t *testing.T) {
	path := mobileConfigFile(t)
	device, err := remote.NewDevice("iPhone")
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	seen := time.Now().UnixMilli()
	fake := &fakeMobileServer{devices: []remote.Device{{ID: device.ID, Name: device.Name, PSK: device.PSK, PairedAt: device.PairedAt, LastSeen: seen}}}
	a := New("")
	a.mobileHost.Config = mobileConfig{Port: remote.DefaultPort, Devices: []remote.Device{device}}
	a.mobileHost.Server = fake

	a.syncMobileLastSeen()

	if got := a.mobileHost.Config.Devices[0].LastSeen; got != seen {
		t.Fatalf("app last_seen = %d, want %d", got, seen)
	}
	if err := a.flushMobileConfig(context.Background()); err != nil {
		t.Fatalf("flush mobile config: %v", err)
	}
	cfg := readMobileConfigFile(t, path)
	if len(cfg.Devices) != 1 || cfg.Devices[0].LastSeen != seen {
		t.Fatalf("mobile.json devices = %+v", cfg.Devices)
	}
}
