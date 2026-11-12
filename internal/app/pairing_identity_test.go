package app

import (
	"path/filepath"
	"runtime"
	"testing"

	"jijm/internal/remote"
)

// pairingHostKindForTest is the kind the app must put in a pairing link on
// this platform.
func pairingHostKindForTest() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return "linux"
}

// TestPairingLinkCarriesLocalWorkspaceIdentity is the M5 pairing contract:
// pairing opens the local document service so it can name the existing
// workspace and this host, keeps the service until Stop, and records the
// host in the workspace document.
func TestPairingLinkCarriesLocalWorkspaceIdentity(t *testing.T) {
	settings := settingsFile(t)
	mobile := filepath.Join(filepath.Dir(settings), "mobile.json")
	t.Setenv("JIJM_MOBILE", mobile)
	port := freeUDPPort(t)
	writeMobileConfigForTest(t, mobile, false, port)

	a := New("")
	t.Cleanup(a.Stop)
	uri, err := a.CreatePairingDevice("iPhone")
	if err != nil {
		t.Fatalf("CreatePairingDevice: %v", err)
	}
	if a.localDocs == nil {
		t.Fatal("pairing did not open the local document service")
	}
	svc := a.localDocs
	pairing, err := remote.ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse pairing uri: %v", err)
	}
	if pairing.WorkspaceID != svc.WorkspaceID() {
		t.Fatalf("link workspace = %q, want %q", pairing.WorkspaceID, svc.WorkspaceID())
	}
	if pairing.HostID != svc.DeviceID() {
		t.Fatalf("link host = %q, want the local device id %q", pairing.HostID, svc.DeviceID())
	}
	if got, want := pairing.HostKind, pairingHostKindForTest(); got != want {
		t.Fatalf("link host kind = %q, want %q", got, want)
	}

	deviceID := svc.DeviceID()
	svc.mu.Lock()
	host := svc.workspace.Hosts[deviceID]
	var name, kind string
	var lastSeen int64
	if host != nil {
		name, kind, lastSeen = host.Name, host.Kind, host.LastSeenMS
	}
	svc.mu.Unlock()
	if host == nil {
		t.Fatal("pairing did not register the local host in the workspace")
	}
	if name != localHostname() || kind != pairingHostKindForTest() || lastSeen == 0 {
		t.Fatalf("workspace host = %q/%q/%d", name, kind, lastSeen)
	}
}

// TestGUIListenerPairingCarriesWorkspaceIdentity covers the other pairing
// path: a started GUI listener builds its modal link with the same identity
// as a headless direct link.
func TestGUIListenerPairingCarriesWorkspaceIdentity(t *testing.T) {
	settings := settingsFile(t)
	mobile := filepath.Join(filepath.Dir(settings), "mobile.json")
	t.Setenv("JIJM_MOBILE", mobile)
	svc := mustOpenLocalDocs(t, filepath.Join(filepath.Dir(settings), "docs"))
	fake := &fakeMobileServer{}
	installFakeMobileServer(t, fake)

	a := New("")
	a.localDocs = svc
	a.mobile.Port = remote.DefaultPort
	if err := a.setMobileEnabled(true); err != nil {
		t.Fatalf("enable mobile: %v", err)
	}
	t.Cleanup(a.stopMobile)
	a.mobilePairing.open = true
	if err := a.newMobileDevice(); err != nil {
		t.Fatalf("new device: %v", err)
	}
	pairing, err := remote.ParsePairingURI(a.mobilePairing.uri)
	if err != nil {
		t.Fatalf("parse pairing uri: %v", err)
	}
	if pairing.WorkspaceID != svc.WorkspaceID() || pairing.HostID != svc.DeviceID() {
		t.Fatalf("pairing identity = %q/%q, want %q/%q",
			pairing.WorkspaceID, pairing.HostID, svc.WorkspaceID(), svc.DeviceID())
	}
	if pairing.HostKind != pairingHostKindForTest() {
		t.Fatalf("pairing kind = %q, want %q", pairing.HostKind, pairingHostKindForTest())
	}
}
