package app

import (
	"errors"
	"strings"
	"testing"

	"jijm/internal/computer"
	"jijm/internal/remote"
)

func setComputerPermissions(t *testing.T, fake *fakeComputerBackend, perms computer.Permissions) {
	t.Helper()
	fake.mu.Lock()
	fake.perms = perms
	fake.mu.Unlock()
}

func managerWindow(a *App) (computer.Window, bool) {
	manager := a.computerManagerIfAny()
	if manager == nil {
		return computer.Window{}, false
	}
	return manager.Window()
}

func TestComputerWatchSharesTheDesktopManager(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true, Accessibility: true})

	state, err := a.ComputerWatch(42, "sharp")
	if err != nil {
		t.Fatal(err)
	}
	if !state.Mirrored || state.Window == nil || state.Window.ID != 42 {
		t.Fatalf("state = %+v", state)
	}
	if !strings.Contains(state.Status, "正在镜像") || !strings.Contains(state.Status, "Safari · Docs") {
		t.Fatalf("status = %q", state.Status)
	}
	if window, ok := managerWindow(a); !ok || window.ID != 42 {
		t.Fatalf("manager window = %+v ok=%v", window, ok)
	}
	if !a.computer.mobileMirror || !a.computer.mirroring || a.computer.wantID != 42 {
		t.Fatalf("panel state = mobileMirror=%v mirroring=%v want=%d",
			a.computer.mobileMirror, a.computer.mirroring, a.computer.wantID)
	}
	if got := a.mobileComputer.currentProfile(); got != "sharp" {
		t.Fatalf("profile = %q, want sharp", got)
	}
	if !a.mobileComputer.active() {
		t.Fatal("encoder is not running after watch")
	}
	// Watching does not move focus or open another tab.
	if a.inspector.tab != inspectorComputer || !a.git.open {
		t.Fatalf("watch changed the inspector: tab=%v open=%v", a.inspector.tab, a.git.open)
	}

	a.ComputerUnwatch()
	if a.mobileComputer.active() {
		t.Fatal("encoder still running after unwatch")
	}
	if _, ok := managerWindow(a); !ok {
		t.Fatal("unwatch released a mirror the visible panel is showing")
	}
	if a.computer.mobileMirror || !a.computer.mirroring {
		t.Fatalf("panel state = mobileMirror=%v mirroring=%v", a.computer.mobileMirror, a.computer.mirroring)
	}

	// Leaving the tab with no phone attached stops the capture.
	a.selectInspectorTab(inspectorGit)
	if _, ok := managerWindow(a); ok {
		t.Fatal("leaving the tab kept an ownerless capture")
	}
}

func TestComputerUnwatchReleasesAHiddenPanel(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true, Accessibility: true})
	a.git.open = false
	a.inspector.tab = inspectorGit
	a.computer.mirroring = false

	state, err := a.ComputerWatch(42, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if !state.Mirrored {
		t.Fatalf("state = %+v", state)
	}
	if !a.computer.mobileMirror {
		t.Fatal("watch did not record the phone lease")
	}

	a.ComputerUnwatch()
	if _, ok := managerWindow(a); ok {
		t.Fatal("unwatch kept a capture no panel is showing")
	}
	if a.computer.mirroring || a.computer.wantID != 0 {
		t.Fatalf("panel state = mirroring=%v want=%d", a.computer.mirroring, a.computer.wantID)
	}
}

func TestComputerWatchOnTheDesktopWindowKeepsItsCapture(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true, Accessibility: true})

	a.computerSelectWindow(42)
	if window, ok := managerWindow(a); !ok || window.ID != 42 {
		t.Fatalf("desktop mirror = %+v ok=%v", window, ok)
	}
	_, _, _, stops := fake.capture()
	if stops != 0 {
		t.Fatalf("capture stops = %d after the desktop mirror started", stops)
	}

	// A phone choosing the already-mirrored window does not restart capture.
	if _, err := a.ComputerWatch(42, "auto"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, stops := fake.capture(); stops != 0 {
		t.Fatalf("watch restarted the same window: stops = %d", stops)
	}

	// A different window switches the one shared capture.
	if _, err := a.ComputerWatch(43, "saver"); err != nil {
		t.Fatal(err)
	}
	if window, ok := managerWindow(a); !ok || window.ID != 43 {
		t.Fatalf("switched mirror = %+v ok=%v", window, ok)
	}
	if a.computer.wantID != 43 {
		t.Fatalf("wantID = %d, want 43", a.computer.wantID)
	}
}

func TestComputerWatchRejectsUnknownWindow(t *testing.T) {
	a, _, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)

	if _, err := a.ComputerWatch(999, "auto"); !errors.Is(err, remote.ErrUnknownWindow) {
		t.Fatalf("watch error = %v, want remote.ErrUnknownWindow", err)
	}
	if a.mobileComputer.active() {
		t.Fatal("a failed watch started the encoder")
	}
	if _, ok := managerWindow(a); ok {
		t.Fatal("a failed watch mirrored a window")
	}
}

func TestComputerMobileStatusSentences(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)

	setComputerPermissions(t, fake, computer.Permissions{})
	if got := a.ComputerState().Status; got != "缺少屏幕录制权限" {
		t.Fatalf("no-permission status = %q", got)
	}
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true})
	if got := a.ComputerState().Status; got != "缺少辅助功能权限" {
		t.Fatalf("accessibility status = %q", got)
	}
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true, Accessibility: true})
	if got := a.ComputerState().Status; got != "没有镜像窗口" {
		t.Fatalf("idle status = %q", got)
	}

	if _, err := a.ComputerWatch(42, "auto"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.ComputerUnwatch)
	if got := a.ComputerState().Status; !strings.HasPrefix(got, "正在镜像 ") {
		t.Fatalf("mirroring status = %q", got)
	}
}

func TestComputerWindowsMirrorsTheManager(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true, Accessibility: true})

	result, err := a.ComputerWindows()
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Windows) != 2 || result.Windows[0].ID != 42 || result.Windows[1].Name != "shell" {
		t.Fatalf("windows = %+v", result.Windows)
	}
	if !result.Permissions.ScreenCapture || result.Mirrored != nil {
		t.Fatalf("result = %+v", result)
	}

	if _, err := a.ComputerWatch(42, "auto"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.ComputerUnwatch)
	result, err = a.ComputerWindows()
	if err != nil {
		t.Fatal(err)
	}
	if result.Mirrored == nil || result.Mirrored.ID != 42 {
		t.Fatalf("mirrored = %+v", result.Mirrored)
	}
	if !strings.Contains(result.Status, "正在镜像") {
		t.Fatalf("status = %q", result.Status)
	}
}

func TestComputerInputsReachTheSharedMirror(t *testing.T) {
	a, fake, _ := newComputerPanelHarness(t)
	t.Cleanup(a.stopComputer)
	setComputerPermissions(t, fake, computer.Permissions{ScreenCapture: true, Accessibility: true})

	if err := a.ComputerClick(0.5, 0.5, "left", 1); !errors.Is(err, remote.ErrNoWindow) {
		t.Fatalf("click without a mirror = %v", err)
	}
	if _, err := a.ComputerWatch(42, "auto"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.ComputerUnwatch)

	if err := a.ComputerClick(0.25, 0.75, "right", 2); err != nil {
		t.Fatal(err)
	}
	if err := a.ComputerScroll(0.3, 0.4, 0.1, -0.1); err != nil {
		t.Fatal(err)
	}
	if err := a.ComputerType("你好", true); err != nil {
		t.Fatal(err)
	}
	if err := a.ComputerKeys([]string{"cmd+c", "enter"}); err != nil {
		t.Fatal(err)
	}
	if err := a.ComputerKeys([]string{"not-a-key"}); err == nil {
		t.Fatal("an invalid key combination was accepted")
	}

	clicks, scrolls, typed, keys := fake.inputs()
	if len(clicks) != 1 || clicks[0] != (computerClick{id: 42, x: 0.25, y: 0.75, button: "right", clicks: 2}) {
		t.Fatalf("clicks = %+v", clicks)
	}
	// The dragged point is used as-is and deltas become window points.
	if len(scrolls) != 1 || scrolls[0] != (computerScroll{id: 42, x: 0.3, y: 0.4, dx: 128, dy: -72}) {
		t.Fatalf("scrolls = %+v", scrolls)
	}
	if len(typed) != 1 || typed[0] != "你好" {
		t.Fatalf("typed = %+v", typed)
	}
	if len(keys) != 2 {
		t.Fatalf("keys = %+v", keys)
	}
	if keys[0].id != 42 || keys[0].keyCode != 8 || len(keys[0].mods) != 1 || keys[0].mods[0] != "command" {
		t.Fatalf("cmd+c = %+v", keys[0])
	}
	if keys[1].keyCode != 36 {
		t.Fatalf("enter = %+v", keys[1])
	}
}

func TestComputerMapErrorSentinels(t *testing.T) {
	tests := []struct {
		err  error
		want error
	}{
		{computer.ErrNoWindow, remote.ErrNoWindow},
		{computer.ErrPermission, remote.ErrPermission},
		{computer.ErrUnknownWindow, remote.ErrUnknownWindow},
		{computer.ErrUnavailable, remote.ErrUnsupported},
	}
	for _, test := range tests {
		if got := mapComputerError(test.err); !errors.Is(got, test.want) {
			t.Fatalf("mapComputerError(%v) = %v, want %v", test.err, got, test.want)
		}
	}
	if got := mapComputerError(nil); got != nil {
		t.Fatalf("mapComputerError(nil) = %v", got)
	}
	if got := mapComputerError(errors.New("boom")); got == nil || got.Error() != "boom" {
		t.Fatalf("mapComputerError(boom) = %v", got)
	}
}
