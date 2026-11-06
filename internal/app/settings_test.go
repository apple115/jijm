package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// settingsEqual compares two settings values; BrowserTabs makes the struct
// non-comparable with ==.
func settingsEqual(a, b settingsState) bool { return reflect.DeepEqual(a, b) }

// TestMain gives every test a temporary settings file, so a test that
// selects a run never writes the real user config.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "jijm-settings-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	code := m.Run()
	waitSettings()
	os.RemoveAll(dir)
	os.Exit(code)
}

func settingsFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("JIJM_SETTINGS", path)
	// Queued writes run on a background goroutine. Drain them before the
	// test's temporary directories are cleaned up, or the writer can create
	// settings.json while TempDir is removing the directory.
	t.Cleanup(waitSettings)
	return path
}

func TestSettingsRoundTrip(t *testing.T) {
	path := settingsFile(t)
	want := settingsState{
		SessionID:       "sess-1",
		SelectedRun:     "0123456789abcdef",
		SelectedProject: "abcdef01",
		ActiveChat:      "abcdef02",
		Window:          &settingsWindow{W: 1200, H: 800},
		BrowserURL:      "http://localhost:3000/",
		BrowserTabs:     []string{"http://localhost:3000/", "https://example.test/"},
		BrowserTab:      1,
	}
	if err := saveSettings(want); err != nil {
		t.Fatal(err)
	}

	got := loadSettings()
	if got.SessionID != want.SessionID || got.SelectedRun != want.SelectedRun ||
		got.SelectedProject != want.SelectedProject || got.ActiveChat != want.ActiveChat ||
		got.BrowserURL != want.BrowserURL || !reflect.DeepEqual(got.BrowserTabs, want.BrowserTabs) ||
		got.BrowserTab != want.BrowserTab {
		t.Fatalf("loaded %+v", got)
	}
	if got.Window == nil || got.Window.W != 1200 || got.Window.H != 800 {
		t.Fatalf("window %+v", got.Window)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"session_id", "selected_run", "selected_project", "active_chat", "window", "browser_url", "browser_tabs", "browser_tab"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing %q in %s", key, raw)
		}
	}
}

func TestSettingsWithoutRunOrWindowLeaveThemEmpty(t *testing.T) {
	path := settingsFile(t)
	if err := os.WriteFile(path, []byte(`{"session_id":"old-session"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := loadSettings()
	if got.SessionID != "old-session" || got.SelectedRun != "" ||
		got.SelectedProject != "" || got.ActiveChat != "" || got.Window != nil {
		t.Fatalf("legacy settings %+v", got)
	}

	if err := saveSettings(got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"window"`)) ||
		bytes.Contains(raw, []byte(`"selected_run"`)) ||
		bytes.Contains(raw, []byte(`"selected_project"`)) ||
		bytes.Contains(raw, []byte(`"active_chat"`)) ||
		bytes.Contains(raw, []byte(`"browser_url"`)) {
		t.Fatalf("empty fields must be omitted: %s", raw)
	}
}

func TestRestoreRemembersTheSavedChat(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.restoreSettings(settingsState{ActiveChat: "abcdef02"})

	// The chat list arrives with doc.get; until then the id is remembered
	// and the in-memory default stays the visible one.
	if a.restoreChatID != "abcdef02" {
		t.Fatalf("restored chat %q", a.restoreChatID)
	}
	if c := a.active(); c == nil || c.meta.ID != a.chats[0].meta.ID {
		t.Fatalf("active fallback %+v", c)
	}
	// A snapshot before the document must not forget the saved choice.
	if a.restoreChatID != "abcdef02" {
		t.Fatalf("restored chat lost: %q", a.restoreChatID)
	}
}

func TestRestoreSelectsTheSavedProject(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.restoreSettings(settingsState{SelectedProject: "abcdef01"})

	if a.selectedProjectID != "abcdef01" {
		t.Fatalf("selected project %q", a.selectedProjectID)
	}
	// The project record arrives with doc.get; until then the selection is
	// remembered but not displayed.
	if _, ok := a.selectedProject(); ok {
		t.Fatal("a project must not be faked before the document loads")
	}
}

func TestRestoreSelectsSavedRunWhenItAppears(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.restoreSettings(settingsState{SelectedRun: "fedcba9876543210"})

	// No snapshot yet: the chosen run is remembered, not faked.
	a.syncSelection()
	if a.selectedRun != "" || a.pendingSelect != "fedcba9876543210" {
		t.Fatalf("before snapshot selected=%q pending=%q", a.selectedRun, a.pendingSelect)
	}

	a.runs = []Run{{ID: "0123456789abcdef"}, {ID: "fedcba9876543210"}}
	a.syncSelection()
	if a.selectedRun != "fedcba9876543210" || a.selectedIdx != 1 {
		t.Fatalf("restored %q at %d", a.selectedRun, a.selectedIdx)
	}
	if a.pendingSelect != "" || a.restoringSelection {
		t.Fatalf("still waiting: pending=%q restoring=%v", a.pendingSelect, a.restoringSelection)
	}
}

func TestMissingSavedRunFallsBackToFirstRun(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.restoreSettings(settingsState{SelectedRun: "deadbeefdeadbeef"})

	a.runs = []Run{{ID: "0123456789abcdef"}, {ID: "fedcba9876543210"}}
	a.syncSelection()
	if a.selectedRun != "0123456789abcdef" || a.selectedIdx != 0 {
		t.Fatalf("fallback %q at %d", a.selectedRun, a.selectedIdx)
	}
	if a.pendingSelect != "" || a.restoringSelection {
		t.Fatalf("still waiting: pending=%q restoring=%v", a.pendingSelect, a.restoringSelection)
	}

	waitSettings()
	if got := loadSettings().SelectedRun; got != "0123456789abcdef" {
		t.Fatalf("saved selection %q", got)
	}
}

func TestSelectingARunIsSaved(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.runs = []Run{{ID: "fedcba9876543210"}}
	a.syncSelection()

	waitSettings()
	if got := loadSettings().SelectedRun; got != "fedcba9876543210" {
		t.Fatalf("saved selection %q", got)
	}
}

func TestSessionSaveKeepsOtherSettings(t *testing.T) {
	settingsFile(t)
	if err := saveSettings(settingsState{
		SelectedRun:     "0123456789abcdef",
		SelectedProject: "abcdef01",
		Window:          &settingsWindow{W: 1000, H: 700},
	}); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.noteSession("sess-2")
	waitSettings()

	got := loadSettings()
	if got.SessionID != "sess-2" {
		t.Fatalf("session %q", got.SessionID)
	}
	if got.SelectedRun != "0123456789abcdef" {
		t.Fatalf("selection lost: %q", got.SelectedRun)
	}
	if got.SelectedProject != "abcdef01" {
		t.Fatalf("project lost: %q", got.SelectedProject)
	}
	if got.Window == nil || got.Window.W != 1000 || got.Window.H != 700 {
		t.Fatalf("window lost: %+v", got.Window)
	}
}
