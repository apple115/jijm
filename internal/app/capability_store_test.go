package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jijm/internal/claude"
)

const fixtureSkill = "---\nname: review\ndescription: Review a change\n---\nCheck the requested change using the existing hc workflow.\n"

func fixtureCapabilityConfig(t *testing.T) capabilityConfig {
	t.Helper()
	skill, err := parseManagedSkill(fixtureSkill)
	if err != nil {
		t.Fatal(err)
	}
	skill.ID, skill.Source, skill.Enabled = "fixture", "/fixture/skills/review", true
	return capabilityConfig{Version: 1, Skills: []managedSkill{skill}, MCP: []managedMCP{
		{Name: "docs", Enabled: true, Config: claude.MCPServerConfig{Type: "http", URL: "https://docs.invalid/mcp", Headers: map[string]string{"Authorization": "Bearer fixture-secret"}}},
		{Name: "local", Config: claude.MCPServerConfig{Type: "stdio", Command: "/fixture/bin/server", Args: []string{"one argument", "--stdio"}, Env: map[string]string{"TOKEN": "fixture"}}},
	}}
}

func TestCapabilityStoreRoundTripIsolationConflictAndPermissions(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	a.projects = []Project{{ID: "one", Name: "One", Path: "/fixture/one"}, {ID: "two", Name: "Two", Path: "/fixture/two"}}
	first, second := newChatState("first", "one"), newChatState("second", "one")
	if capabilityPath(a.capabilityScopeFor(first)) != capabilityPath(a.capabilityScopeFor(second)) {
		t.Fatal("same project split across chats")
	}
	second.meta.ProjectID = "two"
	path := capabilityPath(a.capabilityScopeFor(first))
	if path == capabilityPath(a.capabilityScopeFor(second)) {
		t.Fatal("project config leaked")
	}
	cfg := fixtureCapabilityConfig(t)
	rev, err := saveCapabilityConfig(path, "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, gotRev, err := readCapabilityConfig(path)
	if err != nil || gotRev != rev || !reflect.DeepEqual(cfg, got) {
		t.Fatalf("round trip %+v %s %v", got, gotRev, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatalf("config permissions %o", info.Mode().Perm())
	}
	if _, err := saveCapabilityConfig(path, "", cfg); err == nil {
		t.Fatal("stale write accepted")
	}
	if _, err := os.Stat(settingsPath()); !os.IsNotExist(err) {
		t.Fatal("global settings touched")
	}
	cfg.MCP = nil
	if _, err := saveCapabilityConfig(path, rev, cfg); err != nil {
		t.Fatal(err)
	}
	other, _, err := readCapabilityConfig(capabilityPath(a.capabilityScopeFor(second)))
	if err != nil || len(other.Skills) != 0 || len(other.MCP) != 0 {
		t.Fatal("other project changed")
	}
}

func TestManagedSkillImportsOnlyValidatedInstructionSnapshot(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(fixtureSkill), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".mcp.json", "hooks.json", "run.sh"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("DO NOT LOAD"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	skill, err := importManagedSkill(dir)
	if err != nil {
		t.Fatal(err)
	}
	if skill.Enabled {
		t.Fatal("import auto-enabled skill")
	}
	skill.Enabled = true
	cfg := capabilityConfig{Version: 1, Skills: []managedSkill{skill}}
	bundles, cleanup, err := prepareManagedSkills(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(bundles) != 1 || bundles[0].Name != managedSkillCommand(skill) {
		t.Fatalf("bundles %+v", bundles)
	}
	var files []string
	if err := filepath.WalkDir(bundles[0].Path, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			rel, _ := filepath.Rel(bundles[0].Path, path)
			files = append(files, rel)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files, []string{".claude-plugin/plugin.json", "skills/review/SKILL.md"}) {
		t.Fatalf("unexpected imported files %v", files)
	}
	raw, _ := os.ReadFile(filepath.Join(bundles[0].Path, "skills", "review", "SKILL.md"))
	if string(raw) != skill.Document {
		t.Fatal("skill body changed")
	}
	cleanup()
	if _, err := os.Stat(bundles[0].Path); !os.IsNotExist(err) {
		t.Fatal("bundle not cleaned")
	}
	cfg.Skills[0].Enabled = false
	bundles, cleanup, err = prepareManagedSkills(cfg, t.TempDir())
	defer cleanup()
	if err != nil || len(bundles) != 0 {
		t.Fatal("disabled skill loaded")
	}
}

func TestManagedSkillRejectsExpandedPermissionsAndInvalidMetadata(t *testing.T) {
	for _, field := range []string{"allowed-tools: Bash", "context: fork", "agent: Explore", "hooks: {}", "model: opus", "name: review\nname: duplicate", " name: nested"} {
		doc := strings.Replace(fixtureSkill, "description:", field+"\ndescription:", 1)
		if _, err := parseManagedSkill(doc); err == nil {
			t.Errorf("accepted %q", field)
		}
	}
	for _, doc := range []string{fixtureSkill + "!`touch /tmp/not-allowed`", strings.Repeat("x", skillLimit+1), "no frontmatter"} {
		if _, err := parseManagedSkill(doc); err == nil {
			t.Error("accepted unsafe/invalid document")
		}
	}
	if _, err := parseManagedSkill("---\nname: review\ndescription: |\n  Multiline description\n  stays data.\nuser-invocable: true\n---\nBody\n"); err != nil {
		t.Fatal(err)
	}
}

func TestCapabilityMCPValidationAndDisabledFiltering(t *testing.T) {
	cfg := fixtureCapabilityConfig(t)
	if got := cfg.mcpServers(); len(got) != 1 || got["docs"].Type != "http" {
		t.Fatalf("disabled server connected %+v", got)
	}
	for _, config := range []claude.MCPServerConfig{{Type: "sdk"}, {Type: "http", URL: "file:///tmp/socket"}, {Type: "http", URL: "https://user:secret@host/mcp"}, {Type: "stdio"}, {Type: "http", URL: "https://fixture.invalid", Command: "injected"}} {
		if err := validateMCP(config); err == nil {
			t.Fatalf("accepted invalid config %+v", config)
		}
	}
	if _, err := decodeCapabilityValues("TOKEN=one\nTOKEN=two"); err == nil {
		t.Fatal("duplicate credential accepted")
	}
	got, err := decodeCapabilityValues("Authorization=Bearer a=b\nX-Fixture=value")
	if err != nil || got["Authorization"] != "Bearer a=b" {
		t.Fatalf("credential parse %+v %v", got, err)
	}
}
