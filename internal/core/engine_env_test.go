package core

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadEngineEnvStoreMissingIsEmpty(t *testing.T) {
	entries, err := LoadEngineEnvStore(filepath.Join(t.TempDir(), "engine-env.json"))
	if err != nil {
		t.Fatalf("LoadEngineEnvStore on missing file: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("entries = %v, want empty", entries)
	}
}

func TestEngineEnvStoreRoundTripAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine-env.json")
	in := []EngineEnvEntry{
		{Key: "OPENCODE_API_KEY", Value: "oc-secret", Enabled: true, Engines: []string{"pi"}},
		{Key: "ANTHROPIC_API_KEY", Value: "sk-ant secret with spaces", Enabled: false},
	}
	if err := SaveEngineEnvStore(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadEngineEnvStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].Key != "ANTHROPIC_API_KEY" || out[1].Key != "OPENCODE_API_KEY" {
		t.Fatalf("entries = %+v, want sorted by key", out)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("engine-env.json perm = %o, want 600", got)
		}
	}
	if err := SaveEngineEnvStore(path, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("store still present after empty save: %v", err)
	}
}

func TestSaveEngineEnvStoreRejectsInvalidKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine-env.json")
	for _, key := range []string{"", "1ABC", "A-B", "A B", "A.B"} {
		if err := SaveEngineEnvStore(path, []EngineEnvEntry{{Key: key, Value: "x", Enabled: true}}); err == nil {
			t.Fatalf("SaveEngineEnvStore(%q) succeeded, want error", key)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("invalid saves must not create the file")
	}
}

func TestEngineEnvMapAndViewsApplyJudgment(t *testing.T) {
	entries := []EngineEnvEntry{
		{Key: "ALL_KEY", Value: "all", Enabled: true},
		{Key: "PI_KEY", Value: "pi", Enabled: true, Engines: []string{"pi"}},
		{Key: "OFF_KEY", Value: "off", Enabled: false},
		{Key: "OTHER_KEY", Value: "other", Enabled: true, Engines: []string{"codex"}},
	}
	applicable := func(engines []string) bool {
		for _, e := range engines {
			if e == "pi" {
				return true
			}
		}
		return len(engines) == 0
	}
	env := EngineEnvMap(entries, applicable)
	if len(env) != 2 || env["ALL_KEY"] != "all" || env["PI_KEY"] != "pi" {
		t.Fatalf("EngineEnvMap = %v, want only ALL_KEY and PI_KEY", env)
	}
	views := EngineEnvViews(entries, applicable)
	applied := map[string]bool{}
	for _, v := range views {
		applied[v.Key] = v.Applied
	}
	if !applied["ALL_KEY"] || !applied["PI_KEY"] || applied["OFF_KEY"] || applied["OTHER_KEY"] {
		t.Fatalf("views applied = %v", applied)
	}
}

func TestEngineEnvTextRoundTrip(t *testing.T) {
	in := []EngineEnvEntry{
		{Key: "OPENCODE_API_KEY", Value: "oc-secret", Enabled: true, Engines: []string{"pi"}},
		{Key: "ANTHROPIC_API_KEY", Value: "sk-ant with spaces #1", Enabled: true},
		{Key: "OLD_KEY", Value: "was-on", Enabled: false, Engines: []string{"claude"}},
		{Key: "EMPTY_KEY", Value: "", Enabled: true},
	}
	text := RenderEngineEnvText(in)
	out, err := ParseEngineEnvText(text)
	if err != nil {
		t.Fatalf("parse rendered text: %v\ntext:\n%s", err, text)
	}
	byKey := map[string]EngineEnvEntry{}
	for _, e := range out {
		byKey[e.Key] = e
	}
	if len(out) != len(in) {
		t.Fatalf("parsed %d entries, want %d\ntext:\n%s", len(out), len(in), text)
	}
	for _, want := range in {
		got, ok := byKey[want.Key]
		if !ok || got.Value != want.Value || got.Enabled != want.Enabled || len(got.Engines) != len(want.Engines) {
			t.Fatalf("%s: got %+v, want %+v\ntext:\n%s", want.Key, got, want, text)
		}
		for i := range want.Engines {
			if got.Engines[i] != want.Engines[i] {
				t.Fatalf("%s engines = %v, want %v", want.Key, got.Engines, want.Engines)
			}
		}
	}
}

func TestParseEngineEnvTextForms(t *testing.T) {
	text := "# a comment\n" +
		"\n" +
		"PLAIN_KEY=plain\n" +
		"export EXPORTED_KEY = spaced \n" +
		"[pi]\n" +
		"export OPENCODE_API_KEY=\"quoted value\"\n" +
		"# export DISABLED_KEY=off\n" +
		"[claude]\n" +
		"export ANTHROPIC_BASE_URL='https://example.test'\n" +
		"export ANTHROPIC_API_KEY=first\n" +
		"export ANTHROPIC_API_KEY=second\n"
	entries, err := ParseEngineEnvText(text)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]EngineEnvEntry{}
	for _, e := range entries {
		byKey[e.Key] = e
	}
	checks := []struct {
		key     string
		value   string
		enabled bool
		engines string
	}{
		{"PLAIN_KEY", "plain", true, ""},
		{"EXPORTED_KEY", "spaced", true, ""},
		{"OPENCODE_API_KEY", "quoted value", true, "pi"},
		{"DISABLED_KEY", "off", false, "pi"},
		{"ANTHROPIC_BASE_URL", "https://example.test", true, "claude"},
		{"ANTHROPIC_API_KEY", "second", true, "claude"}, // duplicate key: last wins
	}
	if len(entries) != len(checks) {
		t.Fatalf("entries = %+v, want %d", entries, len(checks))
	}
	for _, c := range checks {
		got, ok := byKey[c.key]
		if !ok {
			t.Fatalf("missing %s in %+v", c.key, entries)
		}
		engines := ""
		if len(got.Engines) > 0 {
			engines = got.Engines[0]
		}
		if got.Value != c.value || got.Enabled != c.enabled || engines != c.engines {
			t.Fatalf("%s = %+v, want value=%q enabled=%v engines=%q", c.key, got, c.value, c.enabled, c.engines)
		}
	}
}

func TestParseEngineEnvTextErrors(t *testing.T) {
	for _, text := range []string{
		"JUST_A_LINE\n",
		"export 1BAD=x\n",
		"GOOD=1\nbad line without equals\n",
	} {
		if _, err := ParseEngineEnvText(text); err == nil {
			t.Fatalf("ParseEngineEnvText(%q) succeeded, want error", text)
		}
	}
}
