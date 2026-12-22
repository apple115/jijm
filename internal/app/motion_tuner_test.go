package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func TestMotionTunerRendersWhenDeveloperModeIsOn(t *testing.T) {
	t.Cleanup(func() { jui.UpdateMotion(func(v *jui.MotionValues) { *v = jui.MotionDefaults() }) })
	settingsFile(t)
	a := New("")
	a.cfg.DeveloperMode = true
	a.motionTuner.open = true
	a.uiCtx = nil

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	if _, ok := tt.Find("motion tuning panel"); !ok {
		t.Fatalf("tuning panel missing; texts: %v", tt.Texts())
	}
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"Motion tuning", "Squash", "Offset", "Bounce", "+6.6%"} {
		if !strings.Contains(texts, want) {
			t.Errorf("tuning panel missing %q", want)
		}
	}
}

func TestMotionTunerHiddenUnlessDeveloperMode(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.cfg.DeveloperMode = false
	a.motionTuner.open = true

	tt := ui.NewTester(a.View, float32(1200), float32(800))
	tt.Frame()
	if _, ok := tt.Find("motion tuning panel"); ok {
		t.Fatal("tuning panel rendered without developer mode")
	}
}

func TestDeveloperModePersists(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.cfg.DeveloperMode = true
	queueSettings(func(s *settingsState) { s.DeveloperMode = true })
	waitSettings()
	if !loadSettings().DeveloperMode {
		t.Fatal("developer mode did not persist")
	}
	if _, ok := settingsSectionsContains(settingsSectionDeveloper); !ok {
		t.Fatal("developer section missing")
	}
}

func settingsSectionsContains(want settingsSection) (int, bool) {
	for i, s := range settingsSections {
		if s == want {
			return i, true
		}
	}
	return -1, false
}
