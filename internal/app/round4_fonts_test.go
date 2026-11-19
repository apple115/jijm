package app

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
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
		HCPath: "/fixture/hc", Theme: "dark", BrowserURL: "https://example.test/",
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
	tt := ui.NewTester(func(c *ui.Context) {
		b.applyTheme(c)
		themeFont = c.Theme().Font
		b.settingsFonts(c)
	}, 400, 220)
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

func TestRound4FontsNarrowSettingsKeyboard(t *testing.T) {
	proportional, mono := round4NativeFonts(t)
	for _, size := range [][2]int{{360, 320}, {390, 360}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			settingsFile(t)
			a := managementFixture("settings", "light")
			a.openSettings()
			a.draft = "keep composer draft"
			tt := ui.NewTester(a.View, size[0], size[1])
			tt.Frame()
			settingsGoTo(t, tt, "appearance")
			for _, row := range []struct {
				label  string
				target fontTarget
				family string
			}{
				{"interface font", fontInterface, proportional},
				{"body font", fontBody, proportional},
				{"terminal font", fontTerminal, mono},
			} {
				round4TabTo(t, tt, row.label)
				round4VisibleSetting(t, tt, row.label)
				before := a.cfg.Fonts
				tt.Key(ui.Cmd, ui.KeyA)
				tt.Type(row.family)
				if a.cfg.Fonts != before {
					t.Fatal("typing a search applied a font")
				}
				option, ok := tt.Find(row.family)
				if !ok || option.X < 0 || option.Y < 0 || option.X+option.W > float32(size[0])+1 || option.Y+option.H > float32(size[1])+1 {
					t.Fatalf("font option is outside the narrow window: %q %+v", row.family, option)
				}
				tt.Key(0, ui.KeyEnter)
				*before.value(row.target) = row.family
				if a.cfg.Fonts != before || !a.settingsOpen {
					t.Fatalf("keyboard selection affected another setting: %+v", a.cfg.Fonts)
				}
				tt.Key(0, ui.KeyDown)
				tt.Key(0, ui.KeyEscape)
				if !a.settingsOpen {
					t.Fatal("closing a font popup closed Settings")
				}
				round4TabTo(t, tt, "reset "+row.label)
				round4VisibleSetting(t, tt, "reset "+row.label)
				tt.Key(0, ui.KeySpace)
				if *a.cfg.Fonts.value(row.target) != "" {
					t.Fatal("keyboard reset did not restore the default")
				}
			}
			settingsGoTo(t, tt, "paths")
			managementScrollSettings(t, tt, 1000)
			round4TabTo(t, tt, "browse sidecar")
			round4VisibleSetting(t, tt, "browse sidecar")
			round4VisibleSetting(t, tt, "sidecar path")
			// Native tooltips appear on keyboard focus and take Escape before
			// their dialog, so first verify that only the hint is dismissed.
			const tip = "选择 sidecar/main.mjs"
			if !tt.HasText(tip) {
				t.Fatal("keyboard focus did not expose the path action hint")
			}
			tt.Key(0, ui.KeyEscape)
			if tt.HasText(tip) || !a.settingsOpen || a.draft != "keep composer draft" {
				t.Fatal("Escape did not dismiss only the keyboard tooltip")
			}
			tt.Key(0, ui.KeyEscape)
			if a.settingsOpen || a.draft != "keep composer draft" {
				t.Fatalf("closing Settings: open=%v draft=%q", a.settingsOpen, a.draft)
			}
			waitSettings()
			if loadSettings().Fonts != (fontPreferences{}) {
				t.Fatal("keyboard resets did not persist")
			}
		})
	}
}

func TestRound4FontsWorkerPaneFocusAndNoRedundantSetFont(t *testing.T) {
	settingsFile(t)
	proportional, mono := round4NativeFonts(t)
	a := New("")
	a.git.open, a.inspector.tab = true, inspectorTerminal
	a.inspector.docked = false
	a.runs = []Run{{ID: "first", Terminal: "t1", ChatID: a.activeChatID}, {ID: "second", Terminal: "t2", ChatID: a.activeChatID}}
	a.selectedRun = "first"
	a.terminalWorkspace.wide, a.terminalWorkspace.scope, a.terminalWorkspace.secondID = true, a.activeChatID+":", "second"
	states := []*terminalPanelState{&a.terminal, &a.terminalWorkspace.second}
	var screens []*fontRecordingScreen
	var conns []*fakeTermConn
	for i, state := range states {
		conn := newFakeTermConn(a.runs[i].Terminal, 80, 24)
		term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: 2 << 20})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { term.Close() })
		screen := &fontRecordingScreen{termScreen: termScreen{term}}
		state.runID, state.address, state.phase, state.conn, state.screen = a.runs[i].ID, a.runs[i].Terminal, terminalLive, conn, screen
		screens, conns = append(screens, screen), append(conns, conn)
		conn.feed(strings.Repeat("scrollback 中文\r\n", 40) + "ready-for-font-change\r\n")
		round4Wait(t, func() bool { return strings.Contains(string(screen.History()), "ready-for-font-change") })
	}
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	labels := []string{"primary terminal pane", "secondary terminal pane"}
	for _, i := range []int{1, 0} {
		r, ok := tt.Find(labels[i])
		if !ok {
			t.Fatalf("missing %s", labels[i])
		}
		tt.Press(r.X+80, r.Y+80)
		tt.Release(r.X+80, r.Y+80)
		calls := len(screens[i].fonts)
		a.applySettingsFont(fontTerminal, mono)
		tt.Frame()
		a.applySettingsFont(fontInterface, proportional)
		a.applySettingsFont(fontBody, proportional)
		for range 3 {
			tt.Frame()
		}
		if len(screens[i].fonts) != calls+1 {
			t.Fatalf("unrelated family changes or frames repeated SetFont: %+v", screens[i].fonts)
		}
		a.applySettingsFont(fontTerminal, "")
		tt.Frame()
		want := fmt.Sprintf("still-pane-%d", i)
		tt.Type(want)
		round4Wait(t, func() bool {
			conns[i].mu.Lock()
			defer conns[i].mu.Unlock()
			return string(conns[i].written) == want
		})
		for j, state := range states {
			if state.screen != screens[j] || state.conn != conns[j] || state.phase != terminalLive || state.gen != 0 || conns[j].isClosed() || !strings.Contains(string(screens[j].History()), "scrollback 中文") {
				t.Fatalf("font changes replaced or cleared worker pane %d", j)
			}
		}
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
