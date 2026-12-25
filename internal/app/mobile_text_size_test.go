package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
)

func TestMobileFontSizesKeepBaseAtStandard(t *testing.T) {
	t.Cleanup(func() { setTextSizePreferences(textSizePreferences{}) })
	setTextSizePreferences(textSizePreferences{})
	if got := mobileInterfaceSize(13); got != 13 {
		t.Fatalf("standard interface size=%v, want today's hardcoded 13", got)
	}
	if got := mobileCodeSize(11); got != 11 {
		t.Fatalf("standard code size=%v, want 11", got)
	}

	setTextSizePreferences(textSizePreferences{Interface: 2, Body: 4, Code: -1})
	if got := mobileInterfaceSize(13); got != 15 {
		t.Fatalf("large interface size=%v, want 15", got)
	}
	if got := mobileCodeSize(11); got != 10 {
		t.Fatalf("code size must follow code, not body: %v, want 10", got)
	}

	setTextSizePreferences(textSizePreferences{Interface: -4, Code: -4})
	if got := mobileInterfaceSize(10); got != 8 {
		t.Fatalf("smallest tier=%v, want floor 8", got)
	}
}

func TestMobileAdjustTextSizeStepsAndClamps(t *testing.T) {
	settingsFile(t)
	a := NewMobile()

	a.mobileAdjustTextSize(textBody, mobileTextSizeStep)
	if got := textSizeWith(a.cfg.Sizes, textBody, 0); got != 15.5 {
		t.Fatalf("body after +step=%v, want 15.5", got)
	}
	a.mobileAdjustTextSize(textBody, -mobileTextSizeStep)
	a.mobileAdjustTextSize(textBody, -mobileTextSizeStep)
	if got := textSizeWith(a.cfg.Sizes, textBody, 0); got != 14.5 {
		t.Fatalf("body after two -steps=%v, want 14.5", got)
	}

	if got := textSizeWith(a.cfg.Sizes, textInterface, 0); got != 12 {
		t.Fatalf("interface=%v, want untouched 12", got)
	}

	a.cfg.Sizes.Code = 1.37
	a.mobileAdjustTextSize(textCode, mobileTextSizeStep)
	if got := textSizeWith(a.cfg.Sizes, textCode, 0); got != 14 {
		t.Fatalf("code snapped=%v, want 14", got)
	}

	a.cfg.Sizes.Interface = 4
	a.mobileAdjustTextSize(textInterface, mobileTextSizeStep)
	if got := textSizeWith(a.cfg.Sizes, textInterface, 0); got != 16 {
		t.Fatalf("interface at max=%v, want clamped 16", got)
	}
	a.cfg.Sizes.Interface = -3
	a.mobileAdjustTextSize(textInterface, -mobileTextSizeStep)
	if got := textSizeWith(a.cfg.Sizes, textInterface, 0); got != 9 {
		t.Fatalf("interface at min=%v, want clamped 9", got)
	}
	waitSettings()
}

func TestMobileSettingsTextSizeAppliesAndPersists(t *testing.T) {
	settingsFile(t)
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	a.phonePush(phoneRoute{kind: phoneRouteSettings})
	tt := ui.NewTester(a.MobileView, 390, 844)
	tt.Frame()

	for _, label := range []string{
		"settings.textSize.preset.compact",
		"settings.textSize.preset.standard",
		"settings.textSize.preset.large",
		"settings.textSize.preset.extra-large",
		"settings.textSize.terminal.increase",
		"settings.textSize.terminal.decrease",
		"terminal text size value",
		"body text size sample",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("mobile settings missing text-size control %q: %v", label, tt.Texts())
		}
	}

	if err := tt.Click("settings.textSize.preset.large"); err != nil {
		t.Fatalf("click preset large: %v", err)
	}
	tt.Frame()
	if got := textSizeWith(a.cfg.Sizes, textBody, 0); got != 16.5 {
		t.Fatalf("body size=%v, want 16.5", got)
	}
	if got := textSizeWith(a.cfg.Sizes, textInterface, 0); got != 13.5 {
		t.Fatalf("interface size=%v, want 13.5", got)
	}
	if err := tt.Click("settings.textSize.terminal.increase"); err != nil {
		t.Fatalf("click terminal increase: %v", err)
	}
	tt.Frame()
	if got := textSizeWith(a.cfg.Sizes, textTerminal, 0); got != 12.5 {
		t.Fatalf("terminal size=%v, want 12.5", got)
	}

	waitSettings()
	if got := loadSettings().Sizes; got.Interface != 1.5 || got.Body != 1.5 || got.Code != 1.5 || got.Terminal != 0.5 {
		t.Fatalf("persisted sizes=%+v, want interface/body/code=+1.5 terminal=+0.5", got)
	}
}
