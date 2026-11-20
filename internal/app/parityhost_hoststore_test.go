package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"jijm/internal/host"
	"jijm/internal/remote"
)

func TestHostChatCapabilityStoreIsProjectScoped(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	root := t.TempDir()
	skillDir := filepath.Join(root, "skills", "deploy")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	document := "---\nname: deploy\ndescription: Deploy the project\n---\nRun the deploy steps.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}

	a := New("")
	a.cwd = root
	a.projects = []Project{{ID: "p1", Name: "proj", Path: root, Machine: "local"}}
	chat := &chatState{meta: Chat{ID: "c1", ProjectID: "p1", Title: "work"}}
	a.chats = []*chatState{chat}
	a.activeChatID = "c1"

	snapshot, err := a.ChatCapabilities("c1")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Revision != "" || len(snapshot.Skills) != 0 || len(snapshot.MCP) != 0 {
		t.Fatalf("initial snapshot = %+v", snapshot)
	}
	if snapshot.ScopePath != root || snapshot.ScopeLabel != "proj" {
		t.Fatalf("scope = %q %q", snapshot.ScopePath, snapshot.ScopeLabel)
	}

	parsed, err := parseManagedSkill(document)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Source = skillDir
	parsed.ID = "skill-1"
	parsed.Enabled = true
	saved, err := a.SaveChatCapabilities("c1", remote.CapabilitySave{
		Skills: []remote.ManagedSkill{managedSkillToWire(parsed)},
		MCP: []remote.ManagedMCP{{
			Name: "search", Enabled: true,
			Config: remote.MCPConfig{Type: "stdio", Command: "/usr/local/bin/mcp"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision == "" || len(saved.Skills) != 1 || saved.Skills[0].Name != "deploy" ||
		len(saved.MCP) != 1 || saved.MCP[0].Config.Command != "/usr/local/bin/mcp" {
		t.Fatalf("saved snapshot = %+v", saved)
	}
	scope := a.capabilityScopeFor(chat)
	path := capabilityPath(scope)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("host capability file: %v", err)
	}
	if filepath.Dir(path) != filepath.Join(filepath.Dir(settingsPath()), "capabilities") {
		t.Fatalf("capability file = %q", path)
	}

	_, err = a.SaveChatCapabilities("c1", remote.CapabilitySave{Revision: ""})
	if !errors.Is(err, host.ErrCapabilityStale) {
		t.Fatalf("stale save = %v, want ErrCapabilityStale", err)
	}
	_, err = a.SaveChatCapabilities("c1", remote.CapabilitySave{
		Revision: saved.Revision,
		MCP:      []remote.ManagedMCP{{Name: "bad", Config: remote.MCPConfig{Type: "carrier-pigeon"}}},
	})
	if !errors.Is(err, host.ErrCapabilityInvalid) {
		t.Fatalf("invalid save = %v, want ErrCapabilityInvalid", err)
	}

	imported, err := a.ImportChatSkill("c1", skillDir)
	if err != nil {
		t.Fatal(err)
	}
	resolvedSkillDir, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	if imported.Name != "deploy" || imported.Source != resolvedSkillDir || imported.Document == "" {
		t.Fatalf("imported = %+v", imported)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportChatSkill("c1", outside); !errors.Is(err, host.ErrCapabilityInvalid) {
		t.Fatalf("outside import = %v, want ErrCapabilityInvalid", err)
	}
	if _, err := a.ImportChatSkill("c1", "skills/deploy"); !errors.Is(err, host.ErrCapabilityInvalid) {
		t.Fatalf("relative import = %v, want ErrCapabilityInvalid", err)
	}
}

func TestHostChatCapabilityHooksRefuseForeignChats(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	local := &chatState{meta: Chat{ID: "local-1"}}
	foreign := &chatState{meta: Chat{ID: "remote-1", HostID: "box"}}
	a.chats = []*chatState{local, foreign}

	if _, err := a.ChatCapabilities("nope"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("unknown chat = %v", err)
	}
	if _, err := a.ChatCapabilities("remote-1"); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("foreign chat = %v, want ErrUnsupported", err)
	}
	if _, err := a.SaveChatCapabilities("remote-1", remote.CapabilitySave{}); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("foreign save = %v, want ErrUnsupported", err)
	}
	if _, err := a.ImportChatSkill("remote-1", "/work/skill"); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("foreign import = %v, want ErrUnsupported", err)
	}
	if err := a.ChatMCPAction("remote-1", "status", ""); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("foreign MCP = %v, want ErrUnsupported", err)
	}
	if err := a.RestartChat("remote-1"); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("foreign restart = %v, want ErrUnsupported", err)
	}
	if err := a.RestartChat("nope"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("unknown restart = %v", err)
	}
	if err := a.RestartChat("local-1"); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("local restart = %v, want ErrNotReady", err)
	}
}
