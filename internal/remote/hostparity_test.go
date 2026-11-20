package remote

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"jijm/internal/host"
)

type parityCapabilityBackend struct {
	*fakeBackend
	mu         sync.Mutex
	snapshot   CapabilitySnapshot
	saves      []CapabilitySave
	imports    []string
	restarts   []string
	mcpActions []string
	saveErr    error
}

func (b *parityCapabilityBackend) ChatCapabilities(chatID string) (CapabilitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	snapshot := b.snapshot
	snapshot.ChatID = chatID
	return snapshot, nil
}

func (b *parityCapabilityBackend) SaveChatCapabilities(chatID string, save CapabilitySave) (CapabilitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.saveErr != nil {
		return CapabilitySnapshot{}, b.saveErr
	}
	b.saves = append(b.saves, save)
	snapshot := b.snapshot
	snapshot.ChatID = chatID
	snapshot.Revision = "rev-saved"
	snapshot.Skills = save.Skills
	snapshot.MCP = save.MCP
	return snapshot, nil
}

func (b *parityCapabilityBackend) ImportChatSkill(chatID, dir string) (ManagedSkill, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.imports = append(b.imports, chatID+"\x00"+dir)
	return ManagedSkill{ID: "skill-1", Name: "deploy", Source: dir}, nil
}

func (b *parityCapabilityBackend) ChatMCPAction(chatID, action, name string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mcpActions = append(b.mcpActions, chatID+"\x00"+action+"\x00"+name)
	return nil
}

func (b *parityCapabilityBackend) RestartChat(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.restarts = append(b.restarts, chatID)
	return nil
}

func TestServerServesChatCapabilityRPCs(t *testing.T) {
	backend := &parityCapabilityBackend{fakeBackend: newFakeBackend()}
	backend.snapshot = CapabilitySnapshot{
		Revision: "rev-1", ScopeLabel: "jijm", ScopePath: "/work/jijm",
		Skills: []ManagedSkill{{ID: "skill-1", Name: "deploy", Enabled: true, Document: "---\nname: deploy\n---\n"}},
		MCP:    []ManagedMCP{{Name: "search", Enabled: true, Config: MCPConfig{Type: "http", URL: "https://mcp.example"}}},
		MCPStatus: []MCPStatus{
			{Name: "search", Status: "connected"},
		},
		MCPLoaded: true,
	}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.capabilities", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.capabilities failed: %+v", resp.Error)
	}
	var snapshot CapabilitySnapshot
	if err := json.Unmarshal(resp.Result, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Revision != "rev-1" || snapshot.ScopePath != "/work/jijm" ||
		len(snapshot.Skills) != 1 || snapshot.Skills[0].Name != "deploy" ||
		len(snapshot.MCP) != 1 || snapshot.MCP[0].Config.URL != "https://mcp.example" ||
		!snapshot.MCPLoaded || len(snapshot.MCPStatus) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}

	resp = client.request(t, "chat.capabilities.save", map[string]any{
		"chat_id":  "chat-1",
		"revision": "rev-1",
		"skills": []map[string]any{{
			"id": "skill-1", "name": "deploy", "document": "---\nname: deploy\n---\n", "enabled": false,
		}},
		"mcp": []map[string]any{{
			"name": "search", "enabled": false,
			"config": map[string]any{"type": "stdio", "command": "/usr/local/bin/mcp"},
		}},
	})
	if !resp.OK {
		t.Fatalf("chat.capabilities.save failed: %+v", resp.Error)
	}
	var saved CapabilitySnapshot
	if err := json.Unmarshal(resp.Result, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Revision != "rev-saved" || len(saved.Skills) != 1 || saved.Skills[0].Enabled ||
		len(saved.MCP) != 1 || saved.MCP[0].Config.Command != "/usr/local/bin/mcp" {
		t.Fatalf("saved = %+v", saved)
	}
	backend.mu.Lock()
	if len(backend.saves) != 1 || backend.saves[0].Revision != "rev-1" {
		t.Fatalf("host saves = %+v", backend.saves)
	}
	backend.mu.Unlock()

	resp = client.request(t, "chat.capabilities.import", map[string]any{
		"chat_id": "chat-1", "dir": "/work/jijm/skills/deploy",
	})
	if !resp.OK {
		t.Fatalf("chat.capabilities.import failed: %+v", resp.Error)
	}
	var imported ManagedSkill
	if err := json.Unmarshal(resp.Result, &imported); err != nil {
		t.Fatal(err)
	}
	if imported.Name != "deploy" || imported.Source != "/work/jijm/skills/deploy" {
		t.Fatalf("imported = %+v", imported)
	}
	resp = client.request(t, "chat.capabilities.import", map[string]any{"chat_id": "chat-1", "dir": "skill"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("relative import = %+v, want bad_request", resp)
	}

	resp = client.request(t, "chat.capabilities.mcp", map[string]any{
		"chat_id": "chat-1", "action": "reconnect", "name": "search",
	})
	if !resp.OK {
		t.Fatalf("chat.capabilities.mcp failed: %+v", resp.Error)
	}
	backend.mu.Lock()
	if len(backend.mcpActions) != 1 || backend.mcpActions[0] != "chat-1\x00reconnect\x00search" {
		t.Fatalf("mcp actions = %+v", backend.mcpActions)
	}
	backend.mu.Unlock()
	resp = client.request(t, "chat.capabilities.mcp", map[string]any{
		"chat_id": "chat-1", "action": "explode",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("unknown MCP action = %+v, want bad_request", resp)
	}

	resp = client.request(t, "chat.restart", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.restart failed: %+v", resp.Error)
	}
	backend.mu.Lock()
	if len(backend.restarts) != 1 || backend.restarts[0] != "chat-1" {
		t.Fatalf("restarts = %+v", backend.restarts)
	}
	backend.mu.Unlock()
}

func TestServerCapabilityRPCsMapStale(t *testing.T) {
	backend := &parityCapabilityBackend{fakeBackend: newFakeBackend(), saveErr: host.ErrCapabilityStale}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "chat.capabilities.save", map[string]any{
		"chat_id": "chat-1", "revision": "old",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "stale" {
		t.Fatalf("stale save = %+v, want stale", resp)
	}
}

func TestServerCapabilityRPCsUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, newFakeBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	calls := []struct {
		method string
		params map[string]any
	}{
		{"chat.capabilities", map[string]any{"chat_id": "chat-1"}},
		{"chat.capabilities.save", map[string]any{"chat_id": "chat-1", "revision": "rev"}},
		{"chat.capabilities.import", map[string]any{"chat_id": "chat-1", "dir": "/work/skill"}},
		{"chat.capabilities.mcp", map[string]any{"chat_id": "chat-1", "action": "status"}},
		{"chat.restart", map[string]any{"chat_id": "chat-1"}},
	}
	for _, call := range calls {
		resp := client.request(t, call.method, call.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
			t.Fatalf("%s = %+v, want unsupported", call.method, resp)
		}
	}
}

func TestServerServesFilesSearchFromHost(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "app.go"), []byte("package app"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "app.js"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := host.NewLocalHost("test", nil, func(context.Context, host.ProjectRef) (host.Target, error) {
		return host.Target{Cwd: root}, nil
	}, host.Caps{})
	backend := &domainsTestBackend{fakeBackend: newFakeBackend(), local: local}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "files.search", map[string]any{
		"project_id": "proj-1", "query": "app", "limit": 10,
	})
	if !resp.OK {
		t.Fatalf("files.search failed: %+v", resp.Error)
	}
	var result FilesSearchResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Paths) != 1 || result.Paths[0] != "src/app.go" || result.Truncated {
		t.Fatalf("search = %+v", result)
	}
	resp = client.request(t, "files.search", map[string]any{
		"project_id": "proj-1", "query": "app", "limit": 1,
	})
	if !resp.OK {
		t.Fatalf("limited files.search failed: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Paths) != 1 || !result.Truncated {
		t.Fatalf("limited search = %+v", result)
	}
	resp = client.request(t, "files.search", map[string]any{"project_id": "proj-1", "query": "  "})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("empty query = %+v, want bad_request", resp)
	}
	resp = client.request(t, "files.search", map[string]any{"query": "app"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing project = %+v, want bad_request", resp)
	}
}

func TestFilesSearchUnsupportedWithoutHostSearchingFix(t *testing.T) {
	backend := &hostOnlyBackend{local: host.NewLocalHost("test", nil, nil, host.Caps{})}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	resp := client.request(t, "files.search", map[string]any{"project_id": "proj-1", "query": "app"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("files.search = %+v, want unsupported", resp)
	}
}

type hostOnlyBackend struct {
	*fakeBackend
	local *host.LocalHost
}

func (b *hostOnlyBackend) Host() host.Host { return hostSearchless{local: b.local} }

type hostSearchless struct {
	local *host.LocalHost
}

func (h hostSearchless) ID() string              { return h.local.ID() }
func (h hostSearchless) Caps() host.Caps         { return h.local.Caps() }
func (h hostSearchless) Files() host.Files       { return h.local.Files() }
func (h hostSearchless) Git() host.Git           { return h.local.Git() }
func (h hostSearchless) GitHub() host.GitHub     { return h.local.GitHub() }
func (h hostSearchless) Terminal() host.Terminal { return h.local.Terminal() }
