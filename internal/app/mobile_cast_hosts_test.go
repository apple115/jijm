package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func mobileCastTestRecord(id, name, kind string, local bool) remoteHostRecord {
	if local {
		return remoteHostRecord{
			HostID: id, Name: name, Kind: kind, Local: true,
			WorkspaceID: "8f3a1c2d4e5f6071", DeviceID: "0d1e2f3a-4455-4678-9abc-def012345678",
			Socket: "/tmp/jijm-mobile-cast-test.sock",
		}
	}
	rec := testRemoteHostRecord(id, name)
	rec.Kind = kind
	rec.Addrs = []string{"127.0.0.1:1"}
	return rec
}

func TestMobileCastHostsFilterSortAndChoice(t *testing.T) {
	a := NewMobile()
	studio := mobileCastTestRecord("1111111111111111", "Studio", "macos", false)
	pc := mobileCastTestRecord("2222222222222222", "PC", "windows", false)
	vps := mobileCastTestRecord("3333333333333333", "VPS", "linux", false)
	phone := mobileCastTestRecord("4444444444444444", "Phone", "macos", true)
	a.remoteHosts = settingsHostManagerForTest(t, studio, pc, vps, phone)

	hosts := a.mobileCastHosts()
	if len(hosts) != 2 {
		t.Fatalf("mobileCastHosts() = %+v, want only Mac and Windows hosts", hosts)
	}
	if hosts[0].Name != "PC" || hosts[1].Name != "Studio" {
		t.Fatalf("mobileCastHosts order = %q, %q; want PC, Studio", hosts[0].Name, hosts[1].Name)
	}
	if got := a.mobileCastHostLabel(studio.HostID); got != "Studio" {
		t.Fatalf("mobileCastHostLabel(Studio) = %q", got)
	}

	if id, picker := mobileCastChoice(hosts, ""); !picker || id != "" {
		t.Fatalf("choice with multiple hosts = (%q, %v), want picker", id, picker)
	}
	if id, picker := mobileCastChoice(hosts, studio.HostID); picker || id != studio.HostID {
		t.Fatalf("choice preferring Studio = (%q, %v), want direct Studio", id, picker)
	}
	if id, picker := mobileCastChoice(hosts, vps.HostID); !picker || id != "" {
		t.Fatalf("choice preferring uncapturable VPS = (%q, %v), want picker", id, picker)
	}
	if id, picker := mobileCastChoice(hosts[:1], ""); picker || id != pc.HostID {
		t.Fatalf("choice with one host = (%q, %v), want direct PC", id, picker)
	}

	a.mobileOpenScreenCast("")
	if !a.mobileUI.castHostSheet {
		t.Fatal("mobileOpenScreenCast with multiple hosts must open the host sheet")
	}
	if a.mobileUI.castOpen {
		t.Fatal("mobileOpenScreenCast must not start casting before the user picks a host")
	}
}

func TestMobileCastHostSheetSelectsHost(t *testing.T) {
	a := NewMobile()
	studio := mobileCastTestRecord("1111111111111111", "Studio", "macos", false)
	pc := mobileCastTestRecord("2222222222222222", "PC", "windows", false)
	a.remoteHosts = settingsHostManagerForTest(t, studio, pc)
	a.mobileOpenScreenCast("")

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	if _, ok := tt.Find("phone.castHostSheet"); !ok {
		t.Fatalf("host sheet missing: %q", tt.Texts())
	}
	for _, id := range []string{studio.HostID, pc.HostID} {
		if _, ok := tt.Find("cast.host." + id); !ok {
			t.Fatalf("host sheet missing row for %s: %q", id, tt.Texts())
		}
	}
	if !tt.HasText("PC") || !tt.HasText("Studio") {
		t.Fatalf("host sheet should list both host names: %q", tt.Texts())
	}

	// Drop hosts after rendering so selecting does not dial 127.0.0.1:1.
	a.remoteHosts = nil
	if err := tt.Click("cast.host." + pc.HostID); err != nil {
		t.Fatalf("click PC host row: %v", err)
	}
	tt.Frame()
	if a.mobileUI.castHostSheet {
		t.Fatal("host sheet should close after choosing a host")
	}
	if !a.mobileUI.castOpen || a.mobileUI.castHostID != pc.HostID || a.castClient.hostID != pc.HostID {
		t.Fatalf("chosen cast state = open:%v uiHost:%q clientHost:%q, want PC",
			a.mobileUI.castOpen, a.mobileUI.castHostID, a.castClient.hostID)
	}
}

func TestMobileCastHostPillShowsHostAndOpensPicker(t *testing.T) {
	a := NewMobile()
	studio := mobileCastTestRecord("1111111111111111", "Studio", "macos", false)
	pc := mobileCastTestRecord("2222222222222222", "PC", "windows", false)
	a.remoteHosts = settingsHostManagerForTest(t, studio, pc)
	a.mobileUI.castOpen = true
	a.mobileUI.castHostID = studio.HostID
	a.castClient.hostID = studio.HostID
	a.castClient.phase = castPlaying
	a.castClient.sourceAspect = 1.6
	a.castClient.camera = newCastCamera()

	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()
	if _, ok := tt.Find("cast.host"); !ok {
		t.Fatalf("cast view missing current host pill: %q", tt.Texts())
	}
	if !tt.HasText("Studio") {
		t.Fatalf("cast host pill should show current host name: %q", tt.Texts())
	}
	if err := tt.Click("cast.host"); err != nil {
		t.Fatalf("click cast host pill: %v", err)
	}
	tt.Frame()
	if !a.mobileUI.castHostSheet {
		t.Fatal("tapping cast host pill with multiple hosts must open the host picker")
	}
	if _, ok := tt.Find("phone.castHostSheet"); !ok {
		t.Fatalf("host picker should be visible after tapping host pill: %q", tt.Texts())
	}
}
