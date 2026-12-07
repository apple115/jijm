package app

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func round4NativeFonts(t *testing.T) (proportional, mono string) {
	t.Helper()
	families := ui.FontFamilies()
	for _, family := range families {
		if family.Monospaced {
			if len(family.Name) > len(mono) {
				mono = family.Name
			}
		} else if len(family.Name) > len(proportional) {
			proportional = family.Name
		}
	}
	if proportional == "" || mono == "" {
		t.Fatal("native font catalog must provide proportional and monospaced families")
	}
	t.Logf("native families=%d; proportional=%q; monospace=%q", len(families), proportional, mono)
	return
}

func TestRound4FontsRestoreThroughLoadConfig(t *testing.T) {
	path := settingsFile(t)
	t.Setenv("JIJM_HC", "")
	proportional, mono := round4NativeFonts(t)
	seed := settingsState{
		SessionID: "kept-session", ActiveChat: "kept-chat", SelectedProject: "kept-project",
		HCPath: "/fixture/hc", Theme: "dark",
		Fonts: fontPreferences{Interface: proportional, Body: mono, Terminal: mono},
	}
	if err := saveSettings(seed); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.loadConfig()
	if !settingsEqual(a.cfg, seed) || a.restoreSessionID != seed.SessionID || a.restoreChatID != seed.ActiveChat {
		t.Fatalf("startup lost saved preferences or session metadata: %+v", a.cfg)
	}
	for target, want := range map[fontTarget]string{fontInterface: proportional, fontBody: mono, fontTerminal: mono} {
		if got := a.fontFamily(target); got != want {
			t.Fatalf("startup family %d=%q, want %q", target, got, want)
		}
	}

	// A file copied from another setup may name a real but proportional terminal
	// font. Rendering must fall back without changing that saved preference.
	seed.Fonts.Terminal = proportional
	if err := saveSettings(seed); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b := New("")
	b.loadConfig()
	var themeFont string
	tt := ui.NewTester(func() {
		c := ui.Current()
		b.applyTheme()
		themeFont = c.Theme().Font
		b.settingsFonts()
	}, float32(400), float32(220))
	tt.Frame()
	if themeFont != proportional || b.fontFamily(fontBody) != mono || b.fontFamily(fontTerminal) != "monospace" || b.cfg.Fonts != seed.Fonts {
		t.Fatalf("startup fallback crossed font targets: theme=%q config=%+v", themeFont, b.cfg.Fonts)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("loading/rendering rewrote saved fonts: err=%v", err)
	}
	for _, option := range availableFonts().mono[1:] {
		if option == proportional {
			t.Fatal("terminal picker offers the rejected proportional family")
		}
	}

	b.applySettingsFont(fontTerminal, "")
	waitSettings()
	seed.Fonts.Terminal = ""
	restored := New("")
	restored.loadConfig()
	if !settingsEqual(restored.cfg, seed) || restored.fontFamily(fontTerminal) != "monospace" {
		t.Fatalf("reset did not survive startup or overwrote other settings: %+v", restored.cfg)
	}
}

func round4TabTo(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	for range 40 {
		if tt.Focused(label) {
			return
		}
		tt.Key(0, ui.KeyTab)
		tt.Frame()
	}
	t.Fatalf("keyboard focus did not reach %q", label)
}

func round4VisibleSetting(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	r, found := tt.Find(label)
	viewport, present := tt.Find("settings content")
	if !found || !present || r.W <= 0 || r.H <= 0 || r.X < viewport.X-1 || r.X+r.W > viewport.X+viewport.W+1 || r.Y < viewport.Y-1 || r.Y+r.H > viewport.Y+viewport.H+1 {
		t.Fatalf("setting %q is outside its scroll viewport: control=%+v viewport=%+v", label, r, viewport)
	}
}

func round4Wait(t *testing.T, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatal("native terminal did not reach the expected history/input state")
		}
		time.Sleep(time.Millisecond)
	}
}
