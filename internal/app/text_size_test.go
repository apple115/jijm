package app

import (
	"os"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestTextSizeDefaultsAndExplicitOffsets(t *testing.T) {
	standard := textSizePreferences{}
	for _, tc := range []struct {
		category textCategory
		base     float32
	}{
		{textInterface, 12},
		{textBody, 13},
		{textCode, 12},
		{textTerminal, 13},
	} {
		if got := textSizeWith(standard, tc.category, 0); got != tc.base {
			t.Fatalf("standard %d=%v, want %v", tc.category, got, tc.base)
		}
	}
	// Explicit tiers keep their distance from the interface default.
	for offset, want := range map[float32]float32{-2: 10, -1.5: 10.5, -1: 11, 0: 12, 1: 13, 4: 16} {
		if got := textSizeWith(standard, textInterface, offset); got != want {
			t.Fatalf("interface offset %v=%v, want %v", offset, got, want)
		}
	}
}

func TestMarkdownCodeSizeKeepsStandardAndFollowsCodePreference(t *testing.T) {
	standard := textSizePreferences{}
	if got := markdownCodeSizeWith(standard, textBodyDefault); got != 0.875 {
		t.Fatalf("standard markdown code size=%v, want 0.875 em", got)
	}
	sizes := textSizePreferences{Body: 1.5, Code: 1}
	body := textSizeWith(sizes, textBody, 0)
	if got, want := markdownCodeSizeWith(sizes, body), (markdownCodeStandard+1)/body; got != want {
		t.Fatalf("markdown code size=%v, want %v", got, want)
	}
}

func TestTextSizePreferencesPersistAndMissingMeansStandard(t *testing.T) {
	path := settingsFile(t)
	want := textSizePreferences{Interface: 1, Body: -1, Code: 2, Terminal: 1}
	if err := saveSettings(settingsState{Theme: "dark", Sizes: want}); err != nil {
		t.Fatal(err)
	}
	got := loadSettings()
	if got.Sizes != want || got.Theme != "dark" {
		t.Fatalf("sizes=%+v theme=%q", got.Sizes, got.Theme)
	}

	if err := os.WriteFile(path, []byte(`{"theme":"light"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	backward := loadSettings()
	if backward.Sizes != (textSizePreferences{}) {
		t.Fatalf("missing sizes did not mean Standard: %+v", backward.Sizes)
	}
	if textSizeWith(backward.Sizes, textBody, 0) != 13 {
		t.Fatal("missing sizes did not resolve the body default")
	}
}

type fontSizeScreen struct {
	fonts []terminal.Font
}

func (s *fontSizeScreen) Resize(cols, rows int)  {}
func (s *fontSizeScreen) Size() (cols, rows int) { return 80, 24 }
func (s *fontSizeScreen) Text() string           { return "" }
func (s *fontSizeScreen) Done() <-chan struct{}  { return nil }
func (s *fontSizeScreen) Close() error           { return nil }
func (s *fontSizeScreen) View() ui.Element {
	return ui.Element{}
}
func (s *fontSizeScreen) SetFont(font terminal.Font) { s.fonts = append(s.fonts, font) }

func TestTextSizeThemeAndTerminalFollowPreferences(t *testing.T) {
	t.Cleanup(func() { setTextSizePreferences(textSizePreferences{}) })
	a := New("")
	a.cfg.Sizes = textSizePreferences{Interface: 1, Body: 1.5, Terminal: 3}
	screens := []*fontSizeScreen{{}, {}, {}}
	item := &terminalItem{name: "终端 1", label: "终端 1", phase: shellLive}
	item.screen = screens[0]
	a.terminals.items = []*terminalItem{item}
	a.terminals.selected = item
	a.terminal.screen = screens[1]
	a.terminalWorkspace.second.screen = screens[2]
	var theme ui.Theme
	tt := ui.NewTester(func() {
		c := ui.Current()
		ui.OnFrame(func(ui.Frame) bool {
			a.applyTheme()
			return true
		})
		ui.Effect(func() { theme = *c.Theme() })
	}, float32(300), float32(160))
	tt.Frame()
	if theme.Font != a.fontFamily(fontInterface) || theme.FontSize != 14.5 {
		t.Fatalf("theme font=%q size=%v", theme.Font, theme.FontSize)
	}
	for i, screen := range screens {
		if len(screen.fonts) != 1 || screen.fonts[0].Size != 16 {
			t.Fatalf("screen %d font calls=%+v", i, screen.fonts)
		}
	}
	a.cfg.Sizes.Terminal = -1
	tt.Frame()
	for i, screen := range screens {
		if len(screen.fonts) != 2 || screen.fonts[1].Size != 12 {
			t.Fatalf("screen %d size change calls=%+v", i, screen.fonts)
		}
	}
}

func TestSettingsTextSizeControlsApplyAndPersist(t *testing.T) {
	settingsFile(t)
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(900), float32(800))
	tt.Frame()
	settingsGoTo(t, tt, "appearance")
	for _, label := range []string{"interface text size", "body text size", "code text size", "terminal text size", "body text size sample"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing text-size control %q: %v", label, tt.Texts())
		}
	}
	scroll := func(dy float32) {
		t.Helper()
		if r, ok := tt.Find("settings content"); ok {
			tt.Scroll(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}, 0, dy)
			tt.Frame()
		}
	}
	scroll(240)
	setSize := func(label, value string) {
		t.Helper()
		managementClick(t, tt, label)
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(value)
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
	}
	setSize("body text size value", "14")
	if a.cfg.Sizes.Body != 1 {
		t.Fatalf("body size=%v", a.cfg.Sizes.Body)
	}
	setSize("body text size value", "13")
	if a.cfg.Sizes.Body != 0 {
		t.Fatalf("body standard=%v", a.cfg.Sizes.Body)
	}
	scroll(-240)
	setSize("interface text size value", "99")
	if a.cfg.Sizes.Interface != 4 {
		t.Fatalf("interface clamp=%v", a.cfg.Sizes.Interface)
	}
	waitSettings()
	got := loadSettings()
	if got.Sizes.Body != 0 || got.Sizes.Interface != 4 {
		t.Fatalf("saved sizes=%+v", got.Sizes)
	}
}

func TestSettingsTextSizeTitlesStayOnOneLineAtLargeInterfaceSize(t *testing.T) {
	settingsFile(t)
	t.Cleanup(func() { setTextSizePreferences(textSizePreferences{}) })
	a := managementFixture("settings", "light")
	a.cfg.Sizes.Interface = 4
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	settingsGoTo(t, tt, "appearance")
	size := textSizeWith(a.cfg.Sizes, textInterface, 0)
	var lineHeight float32
	for _, label := range []string{"interface text size label", "body text size label", "code text size label", "terminal text size label"} {
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("%s title missing: %+v", label, r)
		}
		if r.H >= 2*size {
			t.Fatalf("%s title wrapped at interface size %v: %+v", label, size, r)
		}
		if lineHeight == 0 {
			lineHeight = r.H
		} else if d := r.H - lineHeight; d > 0.5 || d < -0.5 {
			t.Fatalf("%s title height=%v, want %v for aligned rows", label, r.H, lineHeight)
		}
	}
}
