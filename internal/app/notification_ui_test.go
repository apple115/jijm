package app

import (
	"errors"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/bark"
)

func TestNotificationCompletionSoundSettings(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sound control")
	}
	a, fake, posted := notificationHarness(t)
	a.openSettings()
	notificationPost(t, posted)
	tt := ui.NewTester(a.View, float32(820), float32(520))
	tt.Frame()
	settingsGoTo(t, tt, "notifications")
	for _, enabled := range []bool{false, true} {
		if err := tt.Click("completion sound switch"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		waitSettings()
		if loadSettings().MuteCompletionSound == enabled {
			t.Fatalf("saved sound setting, want %v", enabled)
		}
		if !enabled {
			if err := tt.Click("preview completion sound"); err != nil {
				t.Fatal(err)
			}
			if fake.sounds != 1 {
				t.Fatalf("preview played %d times", fake.sounds)
			}
		}
	}
}

func TestNotificationSettingsControlsUseFakeService(t *testing.T) {
	a, fake, posted := notificationHarness(t)
	a.openSettings()
	notificationPost(t, posted)
	tt := ui.NewTester(a.View, float32(820), float32(520))
	tt.Frame()
	settingsGoTo(t, tt, "notifications")
	for _, label := range []string{"notifications", "notification status Authorized", "test notification", "refresh notification status", "system notification settings"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing control %q", label)
		}
	}
	if err := tt.Click("test notification"); err != nil {
		t.Fatal(err)
	}
	notificationPost(t, posted)
	tt.Frame()
	if !tt.HasText("notification status Submitted") {
		t.Fatalf("test result not rendered: %v", tt.Texts())
	}
	_, shown := fake.snapshot()
	if len(shown) != 1 {
		t.Fatalf("test click delivered %d fake notifications", len(shown))
	}
	fake.access = notificationDenied
	if err := tt.Click("refresh notification status"); err != nil {
		t.Fatal(err)
	}
	notificationPost(t, posted)
	tt.Frame()
	if !tt.HasText("notification status Not allowed") {
		t.Fatalf("denial not rendered: %v", tt.Texts())
	}
}

// Native mygo rendering with deterministic permission states. No App.Run,
// notification center, real settings or permission request is involved.
func TestNotificationSettingsStatusLayouts(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		for _, scene := range []struct {
			name   string
			access notificationAuthorization
			err    error
			tested bool
		}{
			{"permission", notificationNotDetermined, nil, false},
			{"denied", notificationDenied, nil, false},
			{"bundle", notificationUnavailable, nil, false},
			{"submitted", notificationAuthorized, nil, true},
			{"failure", notificationAuthorized, errors.New("notification center unavailable"), false},
		} {
			t.Run(appearance+"-"+scene.name, func(t *testing.T) {
				a := New("")
				a.cfg.Theme = appearance
				a.openSettings()
				a.notifications.access, a.notifications.err, a.notifications.tested = scene.access, scene.err, scene.tested
				tt := ui.NewTester(a.View, float32(820), float32(520))
				tt.Frame()
				settingsGoTo(t, tt, "notifications")
				status, _, _ := a.notificationStatusText()
				for _, label := range []string{"notifications", "notification status " + status, "test notification", "refresh notification status", "system notification settings"} {
					bounds, ok := tt.Find(label)
					if !ok || bounds.X < 0 || bounds.Y < 0 || bounds.X+bounds.W > 820 || bounds.Y+bounds.H > 520 {
						t.Fatalf("control clipped: %s %+v", label, bounds)
					}
				}
			})
		}
	}
}

func TestNotificationSettingsShowBarkControls(t *testing.T) {
	a, _, posted := notificationHarness(t)
	a.cfg.Bark = &bark.Config{Key: "abc123", Server: "https://bark.example.com"}
	a.openSettings()
	notificationPost(t, posted)
	tt := ui.NewTester(a.View, float32(820), float32(520))
	tt.Frame()
	settingsGoTo(t, tt, "notifications")
	for _, label := range []string{"bark key or url", "test bark notification", "bark completion"} {
		bounds, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing control %q", label)
		}
		if bounds.X < 0 || bounds.Y < 0 || bounds.X+bounds.W > 820 || bounds.Y+bounds.H > 520 {
			t.Fatalf("control clipped: %s %+v", label, bounds)
		}
	}
}
