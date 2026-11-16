package app

import (
	"path/filepath"
	"testing"
)

// TestBotSettingsPathsHonorSettingsOverride is the path rule: everything the
// bot owns sits under the directory the app already uses for settings, so
// JIJM_SETTINGS moves the whole layout and no other root is invented.
func TestBotSettingsPathsHonorSettingsOverride(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "conf", "settings.json")
	t.Setenv("JIJM_SETTINGS", settings)
	t.Setenv("JIJM_DOCS", "")

	paths, err := BotSettingsPaths("12345678")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "conf")
	if paths.Settings != settings {
		t.Fatalf("settings %q, want %q", paths.Settings, settings)
	}
	if paths.Root != root {
		t.Fatalf("root %q, want %q", paths.Root, root)
	}
	if want := filepath.Join(root, "memory"); paths.MemoryRoot != want {
		t.Fatalf("memory root %q, want %q", paths.MemoryRoot, want)
	}
	if want := filepath.Join(root, "bot", "projects", "12345678"); paths.BotRoot != want {
		t.Fatalf("bot root %q, want %q", paths.BotRoot, want)
	}
	if want := filepath.Join(root, "memory", "projects", "12345678", "history", "index.sqlite"); paths.HistoryIndex != want {
		t.Fatalf("history index %q, want %q", paths.HistoryIndex, want)
	}

	if got, err := BotMemoryRoot(); err != nil || got != paths.MemoryRoot {
		t.Fatalf("BotMemoryRoot %q %v", got, err)
	}
	if got, err := BotRuntimeRoot("12345678"); err != nil || got != paths.BotRoot {
		t.Fatalf("BotRuntimeRoot %q %v", got, err)
	}
	if got, err := HistoryIndexPath("12345678"); err != nil || got != paths.HistoryIndex {
		t.Fatalf("HistoryIndexPath %q %v", got, err)
	}

	// The local document directory the app already opens derives from the
	// same base, which is the point of not hardcoding a root.
	if got := localDocsDir(); got != filepath.Join(root, "docs") {
		t.Fatalf("local docs dir %q", got)
	}
}

// TestBotSettingsPathsRejectsUnsafeProjectID keeps a project id from escaping
// the settings directory: it is one path element, never a path.
func TestBotSettingsPathsRejectsUnsafeProjectID(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	for _, projectID := range []string{"", "  ", ".", "..", "../etc", "a/b", `a\b`, string([]byte{0})} {
		if _, err := BotSettingsPaths(projectID); err == nil {
			t.Fatalf("project id %q was accepted", projectID)
		}
	}
	if _, err := BotRuntimeRoot(".."); err == nil {
		t.Fatal("BotRuntimeRoot accepted ..")
	}
	if _, err := HistoryIndexPath("a/b"); err == nil {
		t.Fatal("HistoryIndexPath accepted a path separator")
	}
}
