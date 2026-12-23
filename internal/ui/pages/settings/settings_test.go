package settings

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo/ui"
)

func testText() TextSizes {
	return TextSizes{
		Base:     [4]float32{12, 13, 12, 13},
		Selected: [4]uint8{1, 1, 1, 1},
		Family:   [4]string{"system-ui", "system-ui", "monospace", "monospace"},
	}
}

func renderPage(t *testing.T, m Model) (*ui.Tester, *[]Command) {
	t.Helper()
	got := &[]Command{}
	tt := ui.NewTester(func() {
		Render(m, func(cmd Command) {
			*got = append(*got, cmd)
		})
	}, 1000, 900)
	tt.Frame()
	return tt, got
}

func lastCommand(t *testing.T, got *[]Command) Command {
	t.Helper()
	if len(*got) == 0 {
		t.Fatal("no command was dispatched")
	}
	return (*got)[len(*got)-1]
}

func TestRenderEmptyModelIsStable(t *testing.T) {
	tt, got := renderPage(t, Model{})
	first := tt.Texts()
	tt.Frame()
	second := tt.Texts()
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("empty model frame changed:\nfirst=%q\nsecond=%q", first, second)
	}
	if len(*got) != 0 {
		t.Fatalf("an untouched frame dispatched %+v", *got)
	}
	for _, want := range []string{"Settings", "Appearance", "Model & Theme", "Fonts", "Text size", "Model", "Appearance"} {
		if !tt.HasText(want) {
			t.Fatalf("%q missing from the empty page: %q", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("settings frame"); !ok {
		t.Fatal("the settings frame is missing")
	}
}

func TestRenderPopulatedConnections(t *testing.T) {
	m := Model{
		Section: SectionConnections,
		Text:    testText(),
		Mobile: Mobile{
			Enabled:     true,
			Port:        "47800",
			Listening:   true,
			Status:      "监听中 · 127.0.0.1:47800",
			StatusTone:  ToneSuccess,
			StatusGlyph: GlyphDot,
			Relay: Relay{
				Enabled:     true,
				URL:         "https://relay.example.com",
				Status:      "已连接",
				StatusTone:  ToneSuccess,
				StatusGlyph: GlyphDot,
				Room:        "room-1",
			},
		},
		Hosts: Hosts{
			List: []RemoteHost{
				{ID: "h1", Name: "studio", Kind: "macOS", Status: HostConnected, SyncLine: "上次同步 刚刚"},
				{ID: "h2", Kind: "Linux", Status: HostFailed, SyncLine: "从未同步", ErrorLine: "Dial: refused", ErrorTip: "Dial: refused"},
			},
		},
	}
	tt, _ := renderPage(t, m)
	for _, want := range []string{
		"Connections", "Mobile", "监听中 · 127.0.0.1:47800", "Cloudflare Relay",
		"已连接", "studio", "macOS", "h2", "Linux",
	} {
		if !tt.HasText(want) {
			t.Fatalf("%q missing from the populated page: %q", want, tt.Texts())
		}
	}
	for _, want := range []string{
		"mobile port", "mobile status 监听中 · 127.0.0.1:47800",
		"relay status 已连接", "relay room",
		"sync remote host h1", "remove remote host h1", "sync remote host h2", "remove remote host h2",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("%q missing from the host rows: %q", want, tt.Texts())
		}
	}
	first := tt.Texts()
	tt.Frame()
	if !reflect.DeepEqual(first, tt.Texts()) {
		t.Fatal("populated model frame changed")
	}
}

func TestRenderAppearanceShowsChoicesFontsAndSizes(t *testing.T) {
	m := Model{
		Section:     SectionAppearance,
		Text:        testText(),
		ModelChoice: "custom",
		ModelCustom: "my-model",
		ModelErr:    "模型 id 不能包含空格",
		Theme:       "dark",
		Fonts: Fonts{
			All:       []string{"系统默认", "Helvetica"},
			Mono:      []string{"系统默认", "Menlo"},
			Interface: FontChoice{Choice: "Helvetica"},
			Body:      FontChoice{Choice: "系统默认", Default: true},
			Terminal:  FontChoice{Choice: "Menlo"},
		},
	}
	tt, _ := renderPage(t, m)
	for _, want := range []string{
		"Aa 0123 · Interface", "Body preview: let the chat take the stage", "$ hc server start · ok",
		"模型 id 不能包含空格", "Dark", "Small", "Standard", "Large", "Extra large",
	} {
		if !tt.HasText(want) {
			t.Fatalf("%q missing from the appearance page: %q", want, tt.Texts())
		}
	}
	for _, want := range []string{
		"interface font", "body font", "terminal font", "model id",
		"reset interface font", "reset terminal font",
		"interface text size", "body text size", "code text size", "terminal text size",
		"code text size sample",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("%q missing from the appearance page: %q", want, tt.Texts())
		}
	}
}

func TestRenderPathsShowsProgramsAndPresets(t *testing.T) {
	m := Model{
		Section: SectionPaths,
		Text:    testText(),
		Paths: Paths{
			HC:     "/opt/homebrew/bin/hc",
			Claude: "/usr/local/bin/claude",
			GitHub: "/opt/homebrew/bin/gh",
		},
		Presets: Presets{
			List: []TerminalPreset{
				{ID: "p1", Name: "agy", Command: "agy"},
				{ID: "p2", Name: "claude", Command: "claude", HostOverrides: 2},
			},
			Editor: PresetEditor{Open: true, EditingID: "p1", Name: "agy", Command: "agy", Err: "名称和默认命令不能为空"},
		},
	}
	tt, _ := renderPage(t, m)
	for _, want := range []string{
		"Binary locations", "GitHub", "hc path", "claude path", "gh path", "github repos path",
		"Terminal quick launch", "terminal preset row agy", "terminal preset row claude",
		"2 hosts with overrides", "terminal preset editor", "Edit terminal preset", "名称和默认命令不能为空",
	} {
		if !tt.HasText(want) {
			t.Fatalf("%q missing from the paths page: %q", want, tt.Texts())
		}
	}
}

func TestNavAndCloseEmitCommands(t *testing.T) {
	tt, got := renderPage(t, Model{Text: testText()})
	if err := tt.Click("settings nav paths"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (SelectSection{Section: SectionPaths}) {
		t.Fatalf("nav command = %#v, want SelectSection paths", cmd)
	}
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (Close{}) {
		t.Fatalf("close command = %#v, want Close", cmd)
	}
}

func TestTextSizeButtonEmitsCommand(t *testing.T) {
	tt, got := renderPage(t, Model{Text: testText()})
	if err := tt.Click("body text size Large"); err != nil {
		t.Fatal(err)
	}
	want := SetTextSize{Category: TextBody, Preset: 2}
	if cmd := lastCommand(t, got); cmd != want {
		t.Fatalf("text size command = %#v, want %#v", cmd, want)
	}
}

func TestPresetButtonsEmitCommands(t *testing.T) {
	m := Model{
		Section: SectionPaths,
		Text:    testText(),
		Presets: Presets{List: []TerminalPreset{{ID: "p1", Name: "agy", Command: "agy"}}},
	}
	tt, got := renderPage(t, m)
	if err := tt.Click("add terminal preset"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (AddTerminalPreset{}) {
		t.Fatalf("add command = %#v", cmd)
	}
	if err := tt.Click("edit terminal preset p1"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (EditTerminalPreset{ID: "p1"}) {
		t.Fatalf("edit command = %#v", cmd)
	}
	if err := tt.Click("delete terminal preset p1"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (DeleteTerminalPreset{ID: "p1"}) {
		t.Fatalf("delete command = %#v", cmd)
	}
}

func TestPresetEditorEmitsCommands(t *testing.T) {
	m := Model{
		Section: SectionPaths,
		Text:    testText(),
		Presets: Presets{
			Editor: PresetEditor{
				Open:  true,
				Name:  "agy",
				Hosts: []PresetHost{{ID: "h1", Name: "studio", Value: "agy"}},
			},
		},
	}
	tt, got := renderPage(t, m)
	if err := tt.Click("terminal preset name"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("x")
	if cmd := lastCommand(t, got); cmd != (SetTerminalPresetName{Value: "x"}) {
		t.Fatalf("name command = %#v", cmd)
	}
	if err := tt.Click("cancel terminal preset"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (CancelTerminalPreset{}) {
		t.Fatalf("cancel command = %#v", cmd)
	}
	if err := tt.Click("save terminal preset"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (SaveTerminalPreset{}) {
		t.Fatalf("save command = %#v", cmd)
	}
}

func TestHostButtonsEmitCommands(t *testing.T) {
	m := Model{
		Section: SectionConnections,
		Text:    testText(),
		Hosts: Hosts{List: []RemoteHost{
			{ID: "h1", Name: "studio", Kind: "macOS"},
			{ID: "h2", Name: "vps", Kind: "Linux"},
		}},
	}
	tt, got := renderPage(t, m)
	if err := tt.Click("sync remote host h1"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (SyncRemoteHost{HostID: "h1"}) {
		t.Fatalf("sync command = %#v", cmd)
	}
	if err := tt.Click("remove remote host h2"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (RequestRemoveRemoteHost{HostID: "h2"}) {
		t.Fatalf("remove command = %#v", cmd)
	}
	if err := tt.Click("add remote host"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (OpenAddRemoteHost{}) {
		t.Fatalf("add host command = %#v", cmd)
	}
}

func TestHostRemoveConfirmationEmitsCommands(t *testing.T) {
	m := Model{
		Section: SectionConnections,
		Text:    testText(),
		Hosts: Hosts{
			List:     []RemoteHost{{ID: "h1", Name: "studio"}},
			RemoveID: "h1",
		},
	}
	tt, got := renderPage(t, m)
	if err := tt.Click("cancel remove remote host"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (CancelRemoveRemoteHost{}) {
		t.Fatalf("cancel command = %#v", cmd)
	}
	if err := tt.Click("confirm remove remote host"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (ConfirmRemoveRemoteHost{}) {
		t.Fatalf("confirm command = %#v", cmd)
	}
}

func TestMobileSwitchEmitsCommand(t *testing.T) {
	m := Model{Section: SectionConnections, Text: testText()}
	tt, got := renderPage(t, m)
	if err := tt.Click("mobile access"); err != nil {
		t.Fatal(err)
	}
	if cmd := lastCommand(t, got); cmd != (SetMobileEnabled{Enabled: true}) {
		t.Fatalf("switch command = %#v", cmd)
	}
}

func TestRevealedHostEmitsCommand(t *testing.T) {
	m := Model{
		Section: SectionConnections,
		Text:    testText(),
		Hosts: Hosts{
			List:     []RemoteHost{{ID: "h1", Name: "studio"}},
			RevealID: "h1",
		},
	}
	_, got := renderPage(t, m)
	if cmd := lastCommand(t, got); cmd != (HostRevealed{HostID: "h1"}) {
		t.Fatalf("reveal command = %#v", cmd)
	}
}
