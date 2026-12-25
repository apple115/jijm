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
		{textBody, 15},
		{textCode, 12},
		{textTerminal, 12},
	} {
		if got := textSizeWith(standard, tc.category, 0); got != tc.base {
			t.Fatalf("standard %d=%v, want %v", tc.category, got, tc.base)
		}
	}

	for offset, want := range map[float32]float32{-2: 10, -1.5: 10.5, -1: 11, 0: 12, 1: 13, 4: 16} {
		if got := textSizeWith(standard, textInterface, offset); got != want {
			t.Fatalf("interface offset %v=%v, want %v", offset, got, want)
		}
	}
}

func TestMarkdownCodeSizeKeepsStandardAndFollowsCodePreference(t *testing.T) {
	standard := textSizePreferences{}
	if got := markdownCodeSizeWith(standard, textBodyDefault); got != markdownCodeRatio {
		t.Fatalf("standard markdown code size=%v, want %v em", got, markdownCodeRatio)
	}
	if got := markdownInlineCodeSizeWith(standard, textBodyDefault); got != markdownInlineCodeRatio {
		t.Fatalf("standard markdown inline code size=%v, want %v em", got, markdownInlineCodeRatio)
	}
	sizes := textSizePreferences{Body: 1.5, Code: 1}
	body := textSizeWith(sizes, textBody, 0)
	if got, want := markdownCodeSizeWith(sizes, body), (markdownCodeStandard+1)/body; got != want {
		t.Fatalf("markdown code size=%v, want %v", got, want)
	}
	if got, want := markdownInlineCodeSizeWith(sizes, body), (markdownInlineCodeStandard+1)/body; got != want {
		t.Fatalf("markdown inline code size=%v, want %v", got, want)
	}
}

func TestTextSizePreferencesPersistAndMissingMeansStandard(t *testing.T) {
	path := settingsFile(t)
	want := textSizePreferences{Interface: 1.5, Body: 1.5, Code: 1.5, Terminal: 1}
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
	if textSizeWith(backward.Sizes, textBody, 0) != 15 {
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
	a.cfg.Sizes = textSizePreferences{Interface: 1.5, Body: 1.5, Code: 1.5, Terminal: 3}
	screens := []*fontSizeScreen{{}}
	a.chatTerm.screen = screens[0]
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
	if theme.Font != a.fontFamily(fontInterface) || theme.FontSize != 16.5 {
		t.Fatalf("theme font=%q size=%v", theme.Font, theme.FontSize)
	}
	for i, screen := range screens {
		if len(screen.fonts) != 1 || screen.fonts[0].Size != 15 {
			t.Fatalf("screen %d font calls=%+v", i, screen.fonts)
		}
	}
	a.cfg.Sizes.Terminal = -1
	tt.Frame()
	for i, screen := range screens {
		if len(screen.fonts) != 2 || screen.fonts[1].Size != 11 {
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
	for _, label := range []string{
		"overall text size",
		"text size preset compact",
		"text size preset standard",
		"text size preset large",
		"text size preset extra-large",
		"terminal text size",
		"body text size sample",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("missing text-size control %q: %v", label, tt.Texts())
		}
	}

	managementClick(t, tt, "text size preset large")
	if a.cfg.Sizes.Interface != 1.5 || a.cfg.Sizes.Body != 1.5 || a.cfg.Sizes.Code != 1.5 || a.cfg.Sizes.Terminal != 0 {
		t.Fatalf("large preset sizes=%+v, want interface/body/code=1.5 terminal=0", a.cfg.Sizes)
	}
	managementClick(t, tt, "text size preset compact")
	if a.cfg.Sizes.Interface != -1 || a.cfg.Sizes.Body != -1 || a.cfg.Sizes.Code != -1 {
		t.Fatalf("compact preset sizes=%+v, want -1", a.cfg.Sizes)
	}

	managementClick(t, tt, "terminal text size value")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("14")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.cfg.Sizes.Terminal != 2 {
		t.Fatalf("terminal size offset=%v, want 2", a.cfg.Sizes.Terminal)
	}

	waitSettings()
	got := loadSettings()
	if got.Sizes.Body != -1 || got.Sizes.Interface != -1 || got.Sizes.Code != -1 || got.Sizes.Terminal != 2 {
		t.Fatalf("saved sizes=%+v", got.Sizes)
	}
}

func TestSettingsTextSizeTitlesStayOnOneLineAtLargeInterfaceSize(t *testing.T) {
	settingsFile(t)
	t.Cleanup(func() { setTextSizePreferences(textSizePreferences{}) })
	a := managementFixture("settings", "light")
	a.cfg.Sizes.applyUnifiedOffset(textSizePresetOffset(textPresetExtraLarge))
	tt := ui.NewTester(a.View, float32(900), float32(900))
	tt.Frame()
	settingsGoTo(t, tt, "appearance")
	size := textSizeWith(a.cfg.Sizes, textInterface, 0)
	var lineHeight float32
	for _, label := range []string{"overall text size label", "terminal text size label"} {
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
