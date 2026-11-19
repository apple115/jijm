package app

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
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
	tt := ui.NewTester(func(c *ui.Context) { a.applyTheme(c); a.settingsFonts(c) }, 400, 240)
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
	tt := ui.NewTester(a.View, 600, 800)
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
	light, dark := *lightAppearance, *darkAppearance
	var got ui.Theme
	tt := ui.NewTester(func(c *ui.Context) {
		a.applyTheme(c)
		got = *c.Theme()
		ui.TextInput(c, &a.draft).Label("font input")
	}, 300, 160)
	for _, mode := range []string{"light", "dark"} {
		a.cfg.Theme = mode
		tt.Frame()
		if got.Font != a.cfg.Fonts.Interface || got.FontSize != 13 || got.Dark != (mode == "dark") {
			t.Fatalf("theme=%+v", got)
		}
	}
	if *lightAppearance != light || *darkAppearance != dark || a.fontFamily(fontBody) != "system-ui" {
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
	const code = "iiiiiiii_WWWWWWWW_code"
	const path = "/tmp/iiiiiiii-WWWWWWWW"
	var expectedUser, expectedLink float32
	tt := ui.NewTester(func(c *ui.Context) {
		a.applyTheme(c)
		expectedUser, _ = c.MeasureText(0, ui.Span{Text: userText, Font: a.fontFamily(fontBody), Size: 13})
		expectedLink, _ = c.MeasureText(0, ui.Span{Text: bodyLink, Font: a.fontFamily(fontBody), Size: 13})
		ui.Column(c).Fill().Children(func() {
			ui.Column(c).Width(260).Children(func() {
				a.chatMarkdown(c, text+"\n\nSee ["+bodyLink+"](https://example.test)\n\nCode [`"+code+"`](https://example.test/code)\n\n```\n"+code+" block\n```")
			})
			a.userMessage(c, ChatItem{Text: userText})
			ui.Text(c, path).Font("monospace").FontSize(12)
		})
	}, 900, 500)
	tt.Frame()
	before := make(map[string]ui.Rect)
	for _, label := range []string{text, userText, bodyLink, code, code + " block", path} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing rendered text %q", label)
		}
		before[label] = r
	}
	a.cfg.Fonts.Body = installedTestFont(t, fontBody, "Courier")
	tt.Frame()
	link, _ := tt.Find(bodyLink)
	t.Logf("Markdown %s: width %v -> %v; native measurement %v", a.cfg.Fonts.Body, before[bodyLink].W, link.W, expectedLink)
	if math.Abs(float64(link.W-expectedLink)) > 2 || link.W == before[bodyLink].W {
		t.Errorf("Markdown font did not reshape: before=%+v after=%+v measured=%v", before[bodyLink], link, expectedLink)
	}
	user, _ := tt.Find(userText)
	if math.Abs(float64(user.W-expectedUser)) > 2 || user.W == before[userText].W {
		t.Errorf("user text did not reshape: before=%v after=%v measured=%v", before[userText].W, user.W, expectedUser)
	}
	for _, label := range []string{code, code + " block", path} {
		r, _ := tt.Find(label)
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

func TestFontTerminalKeepsShellAndBothWorkerStreams(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.runs = []Run{{ID: "a", Terminal: "t1"}, {ID: "b", Terminal: "t2"}}
	a.terminalWorkspace.secondID = "b"
	var screens []*fontRecordingScreen
	var conns []*fakeTermConn
	for i := 0; i < 3; i++ {
		conn := newFakeTermConn(fmt.Sprintf("test%d", i), 80, 24)
		term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: 2 << 20})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { term.Close() })
		screens = append(screens, &fontRecordingScreen{termScreen: termScreen{term}})
		conns = append(conns, conn)
		conn.feed(fmt.Sprintf("history-%d 中文\r\n$ ", i))
	}
	shellItem := &terminalItem{address: "test0", name: "终端 1", phase: shellLive}
	shellItem.screen, shellItem.conn = screens[0], conns[0]
	a.terminals.items = []*terminalItem{shellItem}
	a.terminals.selected = shellItem
	a.terminal.screen, a.terminal.conn, a.terminal.phase = screens[1], conns[1], terminalLive
	a.terminalWorkspace.second.screen, a.terminalWorkspace.second.conn, a.terminalWorkspace.second.phase = screens[2], conns[2], terminalLive
	for i, screen := range screens {
		deadline := time.Now().Add(time.Second)
		for !strings.Contains(string(screen.History()), fmt.Sprintf("history-%d 中文", i)) {
			if time.Now().After(deadline) {
				t.Fatal("native emulator did not consume the fake stream")
			}
			time.Sleep(time.Millisecond)
		}
	}
	tt := ui.NewTester(func(c *ui.Context) {
		a.applyTheme(c)
		ui.Column(c).Fill().Children(func() {
			ui.Column(c).Height(170).Label("font shell").Children(func() { a.terminalScreenView(c, shellItem, false) })
			ui.Column(c).Height(170).Children(func() { a.terminalPaneView(c, &a.terminal) })
			ui.Column(c).Height(170).Children(func() { a.terminalPaneView(c, &a.terminalWorkspace.second) })
		})
	}, 800, 600)
	tt.Frame()
	r, _ := tt.Find("font shell")
	tt.Press(r.X+80, r.Y+50)
	tt.Release(r.X+80, r.Y+50)
	family := installedTestFont(t, fontTerminal, "Menlo")
	a.applySettingsFont(fontTerminal, family)
	tt.Frame()
	tt.Type("keep-focus")
	tt.Frame()
	for i, screen := range screens {
		if len(screen.fonts) != 2 || screen.fonts[1].Family != family || screen.fonts[1].Size != 13 {
			t.Fatalf("screen %d font calls=%+v", i, screen.fonts)
		}
		if conns[i].isClosed() || !strings.Contains(string(screen.History()), fmt.Sprintf("history-%d 中文", i)) {
			t.Fatalf("screen %d lost its connection or output", i)
		}
	}
	deadline := time.Now().Add(time.Second)
	for {
		conns[0].mu.Lock()
		written := string(conns[0].written)
		conns[0].mu.Unlock()
		if written == "keep-focus" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("font change lost terminal focus/input: %q", written)
		}
		time.Sleep(time.Millisecond)
	}
	if shellItem.screen != screens[0] || a.terminal.screen != screens[1] || a.terminalWorkspace.second.screen != screens[2] {
		t.Fatal("font change replaced an emulator")
	}
	a.applySettingsFont(fontTerminal, "")
	tt.Frame()
	for i, screen := range screens {
		if len(screen.fonts) != 3 || screen.fonts[2].Family != "monospace" || conns[i].isClosed() {
			t.Fatalf("screen %d default reset=%+v", i, screen.fonts)
		}
	}
}
