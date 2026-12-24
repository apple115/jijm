package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/remote"
)

// settingsHostManagerForTest builds a manager over a fresh hosts.json that
// holds the given records. It is not started: the settings UI only reads
// the registry state in these tests.
func settingsHostManagerForTest(t *testing.T, records ...remoteHostRecord) *remoteHostManager {
	t.Helper()
	reg := newRemoteHostRegistry(t.TempDir() + "/hosts.json")
	if err := reg.load(); err != nil {
		t.Fatalf("load hosts.json: %v", err)
	}
	for _, rec := range records {
		if err := reg.upsert(rec); err != nil {
			t.Fatalf("upsert %q: %v", rec.HostID, err)
		}
	}
	return newRemoteHostManager(reg, nil, remoteHostManagerConfig{})
}

func TestSettingsHostStatusClassification(t *testing.T) {
	tests := []struct {
		name  string
		state RemoteHostState
		want  remoteHostStatus
	}{
		{"connected", RemoteHostState{Connected: true}, remoteHostConnected},
		{"offline", RemoteHostState{}, remoteHostOffline},
		{"error while connected", RemoteHostState{Connected: true, LastError: "Dial: refused"}, remoteHostFailed},
		{"error while offline", RemoteHostState{LastError: "workspace mismatch"}, remoteHostFailed},
	}
	for _, tt := range tests {
		if got := remoteHostStatusFor(tt.state); got != tt.want {
			t.Errorf("%s: status = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestSettingsHostKindLabel(t *testing.T) {
	for kind, want := range map[string]string{
		"macos": "macOS",
		"linux": "Linux",
		"vps":   "VPS",
		"other": "other",
	} {
		if got := remoteHostKindLabel(kind); got != want {
			t.Errorf("remoteHostKindLabel(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestSettingsHostVersionLabel(t *testing.T) {
	for version, want := range map[string]string{
		"":                    "",
		"   ":                 "",
		"0.1.1-preview.26":    "v0.1.1-preview.26",
		" v0.1.1-preview.26 ": "v0.1.1-preview.26",
	} {
		if got := remoteHostVersionLabel(version); got != want {
			t.Errorf("remoteHostVersionLabel(%q) = %q, want %q", version, got, want)
		}
	}
}

func TestSettingsHostLastSyncText(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local)
	tests := []struct {
		name     string
		lastSync time.Time
		want     string
	}{
		{"never", time.Time{}, "Never synced"},
		{"just now", now.Add(-20 * time.Second), "Synced just now"},
		{"minutes", now.Add(-5 * time.Minute), "Synced 5 min ago"},
		{"hours", now.Add(-3 * time.Hour), "Synced 3 hr ago"},
		{"days", now.Add(-2 * 24 * time.Hour), "Synced 2 days ago"},
		{"old", now.Add(-30 * 24 * time.Hour), "Synced " + now.Add(-30*24*time.Hour).Format("2006-01-02 15:04")},
		{"future clamps", now.Add(time.Minute), "Synced just now"},
	}
	for _, tt := range tests {
		if got := remoteHostSyncLine(tt.lastSync, now); got != tt.want {
			t.Errorf("%s: sync line = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestSettingsHostSyncLineLocalized(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local)
	zh := func(_, zh string) string { return zh }
	for _, tt := range []struct {
		lastSync time.Time
		want     string
	}{
		{time.Time{}, "从未同步"},
		{now.Add(-5 * time.Minute), "5 分钟前同步"},
		{now.Add(-3 * time.Hour), "3 小时前同步"},
		{now.Add(-2 * 24 * time.Hour), "2 天前同步"},
	} {
		if got := remoteHostSyncLineT(tt.lastSync, now, zh); got != tt.want {
			t.Errorf("sync line for %v = %q, want %q", tt.lastSync, got, tt.want)
		}
	}
}

func TestSettingsHostErrorLineTruncates(t *testing.T) {
	short := "Dial: connection refused"
	if got := remoteHostErrorLine(short); got != short {
		t.Fatalf("short error = %q, want it unchanged", got)
	}
	long := strings.Repeat("x", remoteHostErrorLineMax+40)
	got := remoteHostErrorLine(long)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("long error = %q, want an ellipsis", got)
	}
	if n := len([]rune(got)); n != remoteHostErrorLineMax+1 {
		t.Fatalf("long error has %d runes, want %d", n, remoteHostErrorLineMax+1)
	}
	if got := remoteHostErrorLine("dial failed\n  with details"); strings.Contains(got, "\n") {
		t.Fatalf("error line kept a newline: %q", got)
	}
}

func TestSettingsHostAddDialogAcceptsURI(t *testing.T) {
	mgr := settingsHostManagerForTest(t)
	device, err := remote.NewDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	const hostID = "0123456789abcdef"
	uri := testPairingURI(t, "192.0.2.10", 47800, "8f3a1c2d4e5f6071", hostID, device)

	settingsFile(t)
	a := New("")
	a.remoteHosts = mgr
	a.openSettings()
	a.openAddRemoteHost()
	if !a.settingsForm.hosts.addOpen {
		t.Fatal("the add dialog did not open")
	}
	a.settingsForm.hosts.addURI = "  " + uri + "  "
	a.submitAddRemoteHost()

	if a.settingsForm.hosts.addOpen {
		t.Fatal("the add dialog stayed open after a successful pairing")
	}
	if a.settingsForm.hosts.addErr != "" {
		t.Fatalf("add error = %q", a.settingsForm.hosts.addErr)
	}
	if a.settingsForm.hosts.addURI != "" {
		t.Fatalf("add URI = %q, want it cleared", a.settingsForm.hosts.addURI)
	}
	states := a.RemoteHosts()
	if len(states) != 1 || states[0].HostID != hostID {
		t.Fatalf("RemoteHosts = %+v, want the added host", states)
	}
}

func TestSettingsHostAddDialogKeepsOpenOnError(t *testing.T) {
	mgr := settingsHostManagerForTest(t)
	settingsFile(t)
	a := New("")
	a.remoteHosts = mgr
	a.openSettings()
	a.openAddRemoteHost()
	a.settingsForm.hosts.addURI = "not a pairing link"
	a.submitAddRemoteHost()

	if !a.settingsForm.hosts.addOpen {
		t.Fatal("the add dialog closed on a refused link")
	}
	if a.settingsForm.hosts.addErr == "" {
		t.Fatal("the refusal left no inline reason")
	}
	if got := a.RemoteHosts(); len(got) != 0 {
		t.Fatalf("a refused link persisted hosts %+v", got)
	}

	// An empty field is refused in place as well.
	a.settingsForm.hosts.addURI = "   "
	a.settingsForm.hosts.addErr = ""
	a.submitAddRemoteHost()
	if !a.settingsForm.hosts.addOpen || a.settingsForm.hosts.addErr == "" {
		t.Fatalf("an empty link closed=%v err=%q", a.settingsForm.hosts.addOpen, a.settingsForm.hosts.addErr)
	}
}

func TestSettingsHostRemoveNeedsConfirmation(t *testing.T) {
	const hostID = "0123456789abcdef"
	mgr := settingsHostManagerForTest(t, testRemoteHostRecord(hostID, "VPS"))
	settingsFile(t)
	a := New("")
	a.remoteHosts = mgr
	a.openSettings()

	a.requestRemoveRemoteHost(hostID)
	if a.settingsForm.hosts.removeHostID != hostID {
		t.Fatalf("remove state = %q, want %q", a.settingsForm.hosts.removeHostID, hostID)
	}
	if len(a.RemoteHosts()) != 1 {
		t.Fatal("requesting a removal already removed the host")
	}

	a.cancelRemoveRemoteHost()
	if a.settingsForm.hosts.removeHostID != "" {
		t.Fatalf("cancel left remove state %q", a.settingsForm.hosts.removeHostID)
	}
	if len(a.RemoteHosts()) != 1 {
		t.Fatal("cancel removed the host")
	}

	a.requestRemoveRemoteHost(hostID)
	a.confirmRemoveRemoteHost()
	if a.settingsForm.hosts.removeHostID != "" {
		t.Fatalf("confirm left remove state %q", a.settingsForm.hosts.removeHostID)
	}
	if got := a.RemoteHosts(); len(got) != 0 {
		t.Fatalf("confirmed removal left hosts %+v", got)
	}

	// A host already gone reports its error instead of pretending.
	a.requestRemoveRemoteHost(hostID)
	a.confirmRemoveRemoteHost()
	if len(a.notices) == 0 || !a.notices[len(a.notices)-1].isErr {
		t.Fatalf("removing an unknown host produced notices %+v", a.notices)
	}
}

func TestSettingsHostSectionRendersEmptyState(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.openSettings()

	tt := ui.NewTester(a.View, float32(1200), float32(2000))
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	for _, want := range []string{"Remote hosts", "No remote hosts yet", "Add host…"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing from the host section: %q", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("add remote host"); !ok {
		t.Fatalf("the add button is missing: %q", tt.Texts())
	}
}

func TestSettingsHostSectionRendersHostRow(t *testing.T) {
	const hostID = "0123456789abcdef"
	mgr := settingsHostManagerForTest(t, testRemoteHostRecord(hostID, "VPS"))
	settingsFile(t)
	a := New("")
	a.remoteHosts = mgr
	a.openSettings()

	tt := ui.NewTester(a.View, float32(1200), float32(2000))
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	for _, want := range []string{"Remote hosts", "VPS", "Linux", "Never synced"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing from the host row: %q", want, tt.Texts())
		}
	}
	for _, want := range []string{"sync remote host " + hostID, "remove remote host " + hostID} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("%q missing from the host row: %q", want, tt.Texts())
		}
	}
}

func TestHostRoleWarningText(t *testing.T) {
	prev := i18n.Current()
	t.Cleanup(func() { i18n.Set(prev) })
	i18n.Set(i18n.LangEN)
	const want = "Sessions bound to this Mac will show the host as offline; they stay readable and writable and messages queue until it is back on. Migration is not available in v1."
	if got := hostRoleOffWarning(); got != want {
		t.Fatalf("warning = %q, want %q", got, want)
	}
}

func TestHostRoleDisableNeedsConfirmation(t *testing.T) {
	a := New("")
	a.localMobile.answer = func(req remote.LocalMobileRequest) (remote.LocalMobileResult, error) {
		state := remote.LocalMobileState{Enabled: true, Port: remote.DefaultPort, Listening: true}
		if req.Action == "enabled" && req.Enabled != nil {
			state.Enabled, state.Listening = *req.Enabled, *req.Enabled
		}
		return remote.LocalMobileResult{State: state}, nil
	}
	a.mobile = mobileSettings{Enabled: true, Port: remote.DefaultPort}
	a.openSettings()

	a.changeHostRole(false)
	if !a.settingsForm.mobileOffConfirm {
		t.Fatal("turning the host role off did not ask for confirmation")
	}
	if !a.mobile.Enabled {
		t.Fatal("the host role was disabled before confirmation")
	}

	a.cancelHostRoleOff()
	if a.settingsForm.mobileOffConfirm {
		t.Fatal("cancel left the confirmation open")
	}
	if !a.mobile.Enabled {
		t.Fatal("cancel disabled the host role")
	}

	a.changeHostRole(false)
	a.confirmHostRoleOff()
	if a.settingsForm.mobileOffConfirm {
		t.Fatal("confirm left the confirmation open")
	}
	if a.mobile.Enabled {
		t.Fatal("confirm did not disable the host role")
	}

	// Turning it back on needs no confirmation.
	a.changeHostRole(true)
	if a.settingsForm.mobileOffConfirm {
		t.Fatal("turning the host role on asked for confirmation")
	}
	if !a.mobile.Enabled {
		t.Fatal("turning the host role on did not enable it")
	}
}
