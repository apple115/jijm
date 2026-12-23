package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// hoverTip rests the pointer on a named element long enough for its
// tooltip to show in the next frame.
func hoverTip(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no element %q: %q", label, tt.Texts())
	}
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
}

func TestRenameValidatesInPlaceWithoutTruncating(t *testing.T) {
	a := New("")
	c := activeChat(t, a)
	a.chatsLoaded = true
	a.openRename(renameChatKind, c.meta.ID, c.meta.Title)
	tt := ui.NewTester(a.View, float32(1000), float32(700))
	tt.Frame()

	a.renameDialog.name = "   "
	tt.Frame()
	if err := tt.Click("confirm rename"); err != nil {
		t.Fatal(err)
	}
	if !a.renameDialog.open || a.renameDialog.err != "Name cannot be empty" {
		t.Fatalf("empty name: open=%v err=%q", a.renameDialog.open, a.renameDialog.err)
	}
	if !tt.HasText("Name cannot be empty") || len(a.notices) != 0 {
		t.Fatalf("inline error missing or a toast was used: %q notices=%+v", tt.Texts(), a.notices)
	}

	long := strings.Repeat("长", maxChatTitleRunes+1)
	a.renameDialog.name = long
	tt.Frame()
	if !tt.HasText("65 / 64") {
		t.Fatalf("character counter missing: %q", tt.Texts())
	}
	if err := tt.Click("confirm rename"); err != nil {
		t.Fatal(err)
	}
	if !a.renameDialog.open || c.meta.Title != "chat 1" {
		t.Fatalf("long name changed the title: open=%v title=%q", a.renameDialog.open, c.meta.Title)
	}
	if !tt.HasText("Name is at most 64 characters") {
		t.Fatalf("limit missing: %q", tt.Texts())
	}
}

func TestSettingsMobilePortCommitsOnClose(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.localMobile.answer = func(req remote.LocalMobileRequest) (remote.LocalMobileResult, error) {
		state := remote.LocalMobileState{Enabled: true, Port: 47123}
		if req.Action == "port" {
			state.Port = req.Port
		}
		return remote.LocalMobileResult{State: state}, nil
	}
	a.mobile.Port = 47123
	a.openSettings()
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	settingsGoTo(t, tt, "connections")
	r, ok := tt.Find("settings content")
	if !ok {
		t.Fatal("missing settings content")
	}
	tt.Scroll(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}, 0, 10000)
	tt.Frame()
	if err := tt.Click("mobile port"); err != nil {
		t.Fatal(err)
	}
	tt.Command("selectAll")
	tt.Type("47124")
	tt.Frame()
	if a.mobile.Port != 47123 {
		t.Fatalf("typing applied before the field was committed: %d", a.mobile.Port)
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen {
		t.Fatal("settings stayed open")
	}
	if a.mobile.Port != 47124 {
		t.Fatalf("port draft was discarded on close: %d", a.mobile.Port)
	}
}

func TestPairingResetAsksWithTheDeviceCount(t *testing.T) {
	a := New("")
	a.localMobile.answer = func(req remote.LocalMobileRequest) (remote.LocalMobileResult, error) {
		state := remote.LocalMobileState{Port: remote.DefaultPort}
		if req.Action != "reset" {
			for _, d := range a.mobile.Devices {
				state.Devices = append(state.Devices, remote.LocalMobileDevice{ID: d.ID, Name: d.Name, LastSeen: d.LastSeen})
			}
		}
		return remote.LocalMobileResult{State: state}, nil
	}
	a.mobile.Port = remote.DefaultPort
	a.mobile.Devices = []remote.Device{{ID: "dev-1", Name: "iPhone"}}
	a.mobilePairing = mobilePairingState{open: true}
	tt := ui.NewTester(a.View, float32(1000), float32(700))
	tt.Frame()
	if err := tt.Click("reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.mobilePairing.resetOpen {
		t.Fatal("reset did not ask first")
	}
	if !tt.HasText("Remove all 1 devices?") {
		t.Fatalf("confirmation does not name the count: %q", tt.Texts())
	}
	if !tt.Focused("cancel reset pairing") {
		t.Fatal("cancel does not take the initial focus")
	}
	if err := tt.Click("cancel reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.mobile.Devices) != 1 || a.mobilePairing.resetOpen {
		t.Fatalf("cancel changed the devices: %+v", a.mobile.Devices)
	}
	if err := tt.Click("reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("confirm reset pairing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.mobile.Devices) != 0 || a.mobilePairing.resetOpen {
		t.Fatalf("reset left devices=%+v open=%v", a.mobile.Devices, a.mobilePairing.resetOpen)
	}
}

func TestTemplatesDescribeKindsAndKeepInstallErrors(t *testing.T) {
	a := New("")
	state := a.templateState("devbox")
	state.checked, state.home = true, "/home/dev"
	state.precheck = TemplatePrecheck{On: "devbox", Statuses: []TemplateStatus{
		{Kind: TemplateClaude, Path: TemplatePath("/home/dev", TemplateClaude)},
		{Kind: TemplateCodex, Path: TemplatePath("/home/dev", TemplateCodex), Missing: true},
		{Kind: TemplatePi, Path: TemplatePath("/home/dev", TemplatePi)},
	}}
	a.templateModalOn, a.templateModalOpen = "devbox", true
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	if !tt.HasText("Claude Code 的启动模板") {
		t.Fatalf("template descriptions missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("install missing templates"); !ok {
		t.Fatalf("missing template has no labeled action: %q", tt.Texts())
	}

	state.installErr = "模板安装失败：write template jijm-codex.md: disk full"
	tt.Frame()
	if !tt.HasText("disk full") {
		t.Fatalf("install error is not visible in the details pane: %q", tt.Texts())
	}
	state.installErr = ""
	tt.Frame()
	if tt.HasText("disk full") {
		t.Fatal("install error survived an explicit action")
	}
}

func TestSettingsLabelsModelAndAppearance(t *testing.T) {
	a := managementFixture("settings", "light")
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	for _, want := range []string{"language", "theme", "Follow system"} {
		if !tt.HasText(want) {
			t.Errorf("settings row missing %q: %q", want, tt.Texts())
		}
	}
}
