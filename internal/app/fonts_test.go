package app

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func installedTestFont(t *testing.T, target fontTarget, preferred string) string {
	t.Helper()
	if resolvedFont(preferred, target) != "" {
		return preferred
	}
	options := availableFonts().all
	if target == fontTerminal {
		options = availableFonts().mono
	}
	if len(options) < 2 {
		t.Fatal("native font enumeration returned no usable families")
	}
	return options[1]
}

func TestFontPreferencesSaveIndependently(t *testing.T) {
	settingsFile(t)
	seed := settingsState{SessionID: "keep-session", ActiveChat: "keep-chat", HCPath: "/keep/hc", Theme: "dark"}
	if err := saveSettings(seed); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.cfg = seed
	want := fontPreferences{
		Interface: installedTestFont(t, fontInterface, "Helvetica"),
		Body:      installedTestFont(t, fontBody, "Georgia"),
		Terminal:  installedTestFont(t, fontTerminal, "Menlo"),
	}
	for _, target := range []fontTarget{fontInterface, fontBody, fontTerminal} {
		a.applySettingsFont(target, *want.value(target))
	}
	waitSettings()
	loaded, err := readSettings()
	if err != nil || loaded.Fonts != want || a.cfg.Fonts != want {
		t.Fatalf("saved fonts=%+v live=%+v err=%v", loaded.Fonts, a.cfg.Fonts, err)
	}
	loaded.Fonts = fontPreferences{}
	if !settingsEqual(loaded, seed) {
		t.Fatalf("font changes overwrote other settings: %+v", loaded)
	}

	a.cfg = loadSettings()
	a.applySettingsFont(fontBody, fontDefaultLabel)
	waitSettings()
	want.Body = ""
	if got := loadSettings().Fonts; got != want {
		t.Fatalf("body reset changed another font: %+v", got)
	}
	a.applySettingsFont(fontInterface, "")
	a.applySettingsFont(fontTerminal, "")
	waitSettings()
	if got := loadSettings().Fonts; got != (fontPreferences{}) {
		t.Fatalf("defaults were not saved: %+v", got)
	}
}

func TestFontMissingSavedFamilyFallsBackWithoutRewriting(t *testing.T) {
	settingsFile(t)
	missing := fontPreferences{Interface: "jijm missing interface", Body: "jijm missing body", Terminal: "jijm missing terminal"}
	if err := saveSettings(settingsState{Fonts: missing}); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.cfg = loadSettings()
	if a.fontFamily(fontInterface) != "system-ui" || a.fontFamily(fontBody) != "system-ui" || a.fontFamily(fontTerminal) != "monospace" {
		t.Fatal("missing family did not fall back independently")
	}
	tt := ui.NewTester(func() { a.applyTheme(); a.settingsFonts() }, float32(400), float32(240))
	tt.Frame()
	if a.cfg.Fonts != missing || loadSettings().Fonts != missing {
		t.Fatal("rendering a missing font rewrote preferences")
	}
	managementClick(t, tt, "body font")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(ui.Cmd, ui.KeyC)
	if tt.Clipboard() != fontDefaultLabel {
		t.Fatalf("missing font displays %q instead of the default", tt.Clipboard())
	}
	tt.Key(0, ui.KeyEscape)
	managementClick(t, tt, "reset body font")
	waitSettings()
	missing.Body = ""
	if loadSettings().Fonts != missing {
		t.Fatal("missing font cannot be explicitly reset")
	}
}

func TestFontPickerSearchCommitCancelAndReset(t *testing.T) {
	settingsFile(t)
	a := managementFixture("settings", "light")
	tt := ui.NewTester(a.View, float32(600), float32(800))
	tt.Frame()
	settingsGoTo(t, tt, "appearance")
	for _, row := range []struct {
		target fontTarget
		label  string
		font   string
	}{
		{fontInterface, "interface font", installedTestFont(t, fontInterface, "Helvetica")},
		{fontBody, "body font", installedTestFont(t, fontBody, "Georgia")},
		{fontTerminal, "terminal font", installedTestFont(t, fontTerminal, "Menlo")},
	} {
		managementClick(t, tt, row.label)
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type(strings.ToLower(row.font))
		if *a.cfg.Fonts.value(row.target) != "" {
			t.Fatal("search text applied a font before a choice")
		}
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if *a.cfg.Fonts.value(row.target) != row.font {
			t.Fatalf("%s selection=%q want %q", row.label, *a.cfg.Fonts.value(row.target), row.font)
		}
		managementClick(t, tt, row.label)
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type("jijm-no-such-font-family")
		tt.Key(0, ui.KeyEnter)
		tt.Key(0, ui.KeyEscape)
		tt.Key(0, ui.KeyTab)
		tt.Frame()
		if !a.settingsOpen || *a.cfg.Fonts.value(row.target) != row.font {
			t.Fatal("cancel or unmatched text changed the font or closed settings")
		}
		managementClick(t, tt, "reset "+row.label)
		if *a.cfg.Fonts.value(row.target) != "" {
			t.Fatalf("%s reset did not apply immediately", row.label)
		}
	}
	waitSettings()
	if loadSettings().Fonts != (fontPreferences{}) {
		t.Fatal("picker resets were not persisted")
	}

	// The terminal chooser contains only families the native API marks mono.
	managementClick(t, tt, "terminal font")
	for _, family := range ui.FontFamilies() {
		if _, present := tt.Find(family.Name); !family.Monospaced && present {
			t.Fatalf("terminal chooser offered proportional family %q", family.Name)
		}
	}
	tt.Key(0, ui.KeyEscape)
}

func TestFontInterfaceThemeIsLocalAndBodyIsIndependent(t *testing.T) {
	a := New("")
	a.cfg.Fonts.Interface = installedTestFont(t, fontInterface, "Helvetica")
	light, dark := *jui.LightAppearance, *jui.DarkAppearance
	var got ui.Theme
	tt := ui.NewTester(func() {
		c := ui.Current()
		ui.OnFrame(func(ui.Frame) bool {
			a.applyTheme()
			return true
		})
		ui.Effect(func() { got = *c.Theme() })
		ui.TextInput(a.bindString(&a.draft)).Label("font input")
	}, float32(300), float32(160))
	for _, mode := range []string{"light", "dark"} {
		a.cfg.Theme = mode
		tt.Frame()
		if got.Font != a.cfg.Fonts.Interface || got.FontSize != 13 || got.Dark != (mode == "dark") {
			t.Fatalf("theme=%+v", got)
		}
	}
	if *jui.LightAppearance != light || *jui.DarkAppearance != dark || a.fontFamily(fontBody) != "system-ui" {
		t.Fatal("interface font mutated shared themes or the default body family")
	}
	a.cfg.Fonts.Interface = ""
	tt.Frame()
	if got.Font != "system-ui" {
		t.Fatal("restoring the interface default left the custom family")
	}
}

func TestFontBodyChangesRenderedTextButKeepsCodeAndPaths(t *testing.T) {
	a := New("")
	const text = "iiiiiiii iiiiiiii iiiiiiii iiiiiiii iiiiiiii iiiiiiii iiiiiiii iiiiiiii"
	const userText = "iiiiiiii WWWWWWWW user"
	const bodyLink = "iiiiiiii WWWWWWWW link"
	const linkLine = "See " + bodyLink
	const code = "iiiiiiii_WWWWWWWW_code"
	const codeLine = "Code " + code
	const path = "/tmp/iiiiiiii-WWWWWWWW"
	var viewFont string
	view := func() {
		a.applyTheme()
		viewFont = a.fontFamily(fontBody)
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(260)).Children(func() {
				a.chatMarkdown(text + "\n\n" + linkLine + "\n\n" + codeLine + "\n\n```\n" + code + " block\n```")
			})
			a.userMessage(ChatItem{Text: userText})
			ui.Text(path).Style(style.Font("monospace"), style.FontSize(12))
		})
	}
	measure := func() map[string]ui.Rect {
		tt := ui.NewTester(view, float32(900), float32(500))
		tt.Frame()
		out := make(map[string]ui.Rect)
		for _, label := range []string{text, userText, linkLine, codeLine, code + " block", path} {
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("missing rendered text %q: %q", label, tt.Texts())
			}
			out[label] = r
		}
		return out
	}
	before := measure()
	a.cfg.Fonts.Body = installedTestFont(t, fontBody, "Courier")
	after := measure()
	attrs := style.Of(style.Font(a.fontFamily(fontBody)), style.FontSize(13))
	expectedUser := ui.ShapeText(userText, attrs, 0).Width
	user := after[userText]
	if viewFont != a.cfg.Fonts.Body {
		t.Errorf("Markdown body font = %q, want %q", viewFont, a.cfg.Fonts.Body)
	}
	if math.Abs(float64(user.W-expectedUser)) > 2 || user.W == before[userText].W {
		t.Errorf("user text did not reshape: before=%v after=%v measured=%v", before[userText].W, user.W, expectedUser)
	}
	for _, label := range []string{codeLine, code + " block", path} {
		r := after[label]
		t.Logf("monospace %q: %vx%v -> %vx%v", label, before[label].W, before[label].H, r.W, r.H)
		if r.W != before[label].W || r.H != before[label].H {
			t.Errorf("body choice changed monospace %q: before=%+v after=%+v", label, before[label], r)
		}
	}
}

type fontRecordingScreen struct {
	termScreen
	fonts []terminal.Font
}

func (s *fontRecordingScreen) SetFont(font terminal.Font) {
	s.fonts = append(s.fonts, font)
	s.Terminal.SetFont(font)
}
