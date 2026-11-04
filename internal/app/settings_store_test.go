package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestSettingsPreferencesRoundTrip(t *testing.T) {
	path := settingsFile(t)
	want := settingsState{
		Model:         "sonnet",
		Theme:         "dark",
		HCPath:        "/opt/homebrew/bin/hc",
		NodePath:      "/opt/homebrew/bin/node",
		SidecarPath:   "/Applications/jijm.app/Contents/Resources/sidecar/main.mjs",
		Notifications: boolPtr(false),
	}
	if err := saveSettings(want); err != nil {
		t.Fatal(err)
	}

	got := loadSettings()
	if got.Model != want.Model || got.Theme != want.Theme || got.HCPath != want.HCPath ||
		got.NodePath != want.NodePath || got.SidecarPath != want.SidecarPath {
		t.Fatalf("loaded %+v", got)
	}
	if got.notificationsEnabled() {
		t.Fatal("notifications must stay off")
	}
	if got.themePreference() != "dark" {
		t.Fatalf("theme %q", got.themePreference())
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"model", "theme", "hc_path", "node_path", "sidecar_path", "notifications"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing %q in %s", key, raw)
		}
	}
}

func TestMissingPreferencesUseDefaults(t *testing.T) {
	path := settingsFile(t)
	if err := os.WriteFile(path, []byte(`{"session_id":"old-session"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := loadSettings()
	if got.Model != "" || got.HCPath != "" || got.NodePath != "" || got.SidecarPath != "" {
		t.Fatalf("missing preferences must stay empty: %+v", got)
	}
	if !got.notificationsEnabled() {
		t.Fatal("notifications must default to on")
	}
	if got.themePreference() != "system" {
		t.Fatalf("theme default %q", got.themePreference())
	}
}

func TestReadSettingsRejectsACorruptFile(t *testing.T) {
	path := settingsFile(t)
	if err := os.WriteFile(path, []byte(`{"model":`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := readSettings(); err == nil {
		t.Fatal("a corrupt file must be reported")
	}
	// The live loader keeps its old contract: a damaged file reads as the
	// zero value, never as a panic.
	if got := loadSettings(); got.Model != "" || !got.notificationsEnabled() {
		t.Fatalf("fallback %+v", got)
	}
}

func TestLoadConfigFallsBackAndNotifiesOnCorruption(t *testing.T) {
	path := settingsFile(t)
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.loadConfig()

	if a.cfg.Model != "" || a.cfg.HCPath != "" || !a.cfg.notificationsEnabled() {
		t.Fatalf("fallback cfg %+v", a.cfg)
	}
	if len(a.notices) != 1 || !a.notices[0].isErr {
		t.Fatalf("notices %+v", a.notices)
	}
}

func TestLoadConfigUsesTheSavedPreferences(t *testing.T) {
	settingsFile(t)
	if err := saveSettings(settingsState{
		Model:  "opus",
		Theme:  "light",
		HCPath: "/usr/local/bin/hc",
	}); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.loadConfig()

	if a.cfg.Model != "opus" || a.cfg.Theme != "light" {
		t.Fatalf("cfg %+v", a.cfg)
	}
	if a.hcPath != "/usr/local/bin/hc" {
		t.Fatalf("hc path %q", a.hcPath)
	}
	if len(a.notices) != 0 {
		t.Fatalf("notices %+v", a.notices)
	}
}

func TestLoadConfigPrefersJIJMHCOverTheSavedPath(t *testing.T) {
	settingsFile(t)
	if err := saveSettings(settingsState{HCPath: "/saved/hc"}); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(t.TempDir(), "hc")
	if err := os.WriteFile(envPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_HC", envPath)

	a := New("")
	a.loadConfig()

	if a.hcPath != envPath {
		t.Fatalf("hc path %q, want JIJM_HC %q", a.hcPath, envPath)
	}
}

func TestSaveSettingsIsAtomic(t *testing.T) {
	path := settingsFile(t)
	if err := saveSettings(settingsState{Model: "haiku"}); err != nil {
		t.Fatal(err)
	}
	if err := saveSettings(settingsState{Model: "opus"}); err != nil {
		t.Fatal(err)
	}

	// Only the final file remains: the temporary write was renamed, not
	// left beside it.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Fatalf("leftovers in the settings directory: %v", names(entries))
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got settingsState
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("atomic write left invalid JSON: %v (%s)", err, raw)
	}
	if got.Model != "opus" {
		t.Fatalf("saved %+v", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("settings are readable by others: %v", info.Mode())
	}
}

func names(entries []os.DirEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out
}

func TestSettingsPathIsApplicationSupportOnMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS location")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JIJM_SETTINGS", "")

	want := filepath.Join(home, "Library", "Application Support", "jijm", "settings.json")
	if got := settingsPath(); got != want {
		t.Fatalf("settings path %q, want %q", got, want)
	}
}
