package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type parityLink struct {
	calls   []string
	params  []map[string]any
	handler func(method string, params map[string]any, result any) error
}

func (l *parityLink) Call(_ context.Context, method string, params, result any) error {
	l.calls = append(l.calls, method)
	p, _ := params.(map[string]any)
	l.params = append(l.params, p)
	if l.handler != nil {
		return l.handler(method, p, result)
	}
	return nil
}

func decodeParity(t *testing.T, value, into any) error {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func TestRemoteCapabilityControlRoundTrip(t *testing.T) {
	link := &parityLink{handler: func(method string, params map[string]any, result any) error {
		switch method {
		case "chat.capabilities":
			if params["chat_id"] != "chat-1" {
				t.Fatalf("chat.capabilities params = %+v", params)
			}
			return decodeParity(t, CapabilitySnapshot{
				ChatID: "chat-1", Revision: "rev-1", ScopeLabel: "proj",
				Skills: []ManagedSkill{{ID: "s1", Name: "deploy", Enabled: true}},
				MCP:    []ManagedMCP{{Name: "search", Enabled: true, Config: MCPConfig{Type: "http", URL: "https://mcp.example"}}},
			}, result)
		case "chat.capabilities.save":
			save, ok := result.(*CapabilitySnapshot)
			if !ok {
				t.Fatalf("save result type %T", result)
			}
			*save = CapabilitySnapshot{ChatID: "chat-1", Revision: "rev-2"}
			return nil
		case "chat.capabilities.import":
			skill, ok := result.(*ManagedSkill)
			if !ok {
				t.Fatalf("import result type %T", result)
			}
			*skill = ManagedSkill{ID: "s2", Name: "review", Document: "---\nname: review\n---\n"}
			return nil
		case "files.search":
			search, ok := result.(*FilesSearchResult)
			if !ok {
				t.Fatalf("search result type %T", result)
			}
			*search = FilesSearchResult{Paths: []string{"src/app.go"}, Truncated: true}
			return nil
		}
		return nil
	}}
	remote := NewRemoteHost("box", link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ctx := context.Background()

	snapshot, err := remote.Capabilities().Load(ctx, "chat-1")
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Revision != "rev-1" || len(snapshot.Skills) != 1 || snapshot.Skills[0].Name != "deploy" ||
		len(snapshot.MCP) != 1 || snapshot.MCP[0].Config.URL != "https://mcp.example" {
		t.Fatalf("snapshot = %+v", snapshot)
	}

	saved, err := remote.Capabilities().Save(ctx, "chat-1", CapabilitySave{
		Revision: "rev-1",
		Skills:   []ManagedSkill{{ID: "s1", Enabled: false}},
		MCP:      nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision != "rev-2" {
		t.Fatalf("saved = %+v", saved)
	}
	saveParams := link.params[len(link.params)-1]
	if saveParams["revision"] != "rev-1" || saveParams["chat_id"] != "chat-1" {
		t.Fatalf("save params = %+v", saveParams)
	}
	if skills, ok := saveParams["skills"].([]ManagedSkill); !ok || len(skills) != 1 {
		t.Fatalf("save skills = %#v", saveParams["skills"])
	}
	if mcp, ok := saveParams["mcp"].([]ManagedMCP); !ok || len(mcp) != 0 {
		t.Fatalf("save mcp = %#v, want an empty list not null", saveParams["mcp"])
	}

	skill, err := remote.Capabilities().ImportSkill(ctx, "chat-1", "/work/skill")
	if err != nil {
		t.Fatal(err)
	}
	if skill.Name != "review" {
		t.Fatalf("imported = %+v", skill)
	}
	if params := link.params[len(link.params)-1]; params["dir"] != "/work/skill" {
		t.Fatalf("import params = %+v", params)
	}

	if err := remote.Capabilities().MCP(ctx, "chat-1", "reconnect", "search"); err != nil {
		t.Fatal(err)
	}
	if params := link.params[len(link.params)-1]; params["action"] != "reconnect" || params["name"] != "search" {
		t.Fatalf("mcp params = %+v", params)
	}

	search, err := remote.Search().SearchFiles(ctx, ProjectRef{ProjectID: "proj-1"}, "app", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(search.Paths) != 1 || search.Paths[0] != "src/app.go" || !search.Truncated {
		t.Fatalf("search = %+v", search)
	}
	if params := link.params[len(link.params)-1]; params["project_id"] != "proj-1" || params["query"] != "app" || params["limit"] != 10 {
		t.Fatalf("search params = %+v", params)
	}

	if err := remote.ChatControl().Restart(ctx, "chat-1"); err != nil {
		t.Fatal(err)
	}
	if link.calls[len(link.calls)-1] != "chat.restart" {
		t.Fatalf("calls = %v", link.calls)
	}
}

func TestRemoteCapabilityControlRefusesOldHost(t *testing.T) {
	link := &parityLink{}
	old := NewRemoteHost("box", link, Caps{Version: HostCapabilitiesAPIVersion - 1, Domains: DomainsAll})
	ctx := context.Background()
	if _, err := old.Capabilities().Load(ctx, "chat-1"); !errors.Is(err, ErrOutdated) {
		t.Fatalf("load on old host = %v, want ErrOutdated", err)
	}
	if _, err := old.Capabilities().Save(ctx, "chat-1", CapabilitySave{}); !errors.Is(err, ErrOutdated) {
		t.Fatalf("save on old host = %v, want ErrOutdated", err)
	}
	if _, err := old.Capabilities().ImportSkill(ctx, "chat-1", "/work/skill"); !errors.Is(err, ErrOutdated) {
		t.Fatalf("import on old host = %v, want ErrOutdated", err)
	}
	if err := old.Capabilities().MCP(ctx, "chat-1", "status", ""); !errors.Is(err, ErrOutdated) {
		t.Fatalf("mcp on old host = %v, want ErrOutdated", err)
	}
	if err := old.ChatControl().Restart(ctx, "chat-1"); !errors.Is(err, ErrOutdated) {
		t.Fatalf("restart on old host = %v, want ErrOutdated", err)
	}
	if _, err := old.Search().SearchFiles(ctx, ProjectRef{ProjectID: "proj-1"}, "app", 10); !errors.Is(err, ErrOutdated) {
		t.Fatalf("search on old host = %v, want ErrOutdated", err)
	}
	if len(link.calls) != 0 {
		t.Fatalf("an old host was probed with %v", link.calls)
	}
}

func TestSearchProjectFilesRespectsIgnoreAndBounds(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"src", "node_modules", ".git", "docs"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"src/app.go":          "package app",
		"src/app_test.go":     "package app",
		"node_modules/dep.go": "ignored",
		".git/config":         "ignored",
		"docs/app.md":         "package docs",
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "src", "app.go"), filepath.Join(root, "linked.go")); err != nil {
		t.Fatal(err)
	}

	result, err := searchProjectFiles(context.Background(), root, "app", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"docs/app.md", "src/app.go", "src/app_test.go"}
	if len(result.Paths) != len(want) {
		t.Fatalf("paths = %v, want %v", result.Paths, want)
	}
	for i := range want {
		if result.Paths[i] != want[i] {
			t.Fatalf("paths = %v, want %v", result.Paths, want)
		}
	}
	if result.Truncated {
		t.Fatal("an unbounded answer claimed truncation")
	}

	limited, err := searchProjectFiles(context.Background(), root, "app", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited.Paths) != 1 || !limited.Truncated {
		t.Fatalf("limited = %+v", limited)
	}
	if _, err := searchProjectFiles(context.Background(), root, "  ", 0); !errors.Is(err, ErrFileInvalid) {
		t.Fatalf("empty query = %v, want ErrFileInvalid", err)
	}
}

func TestLocalHostSearchFilesResolvesProject(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := NewLocalHost("local", nil, func(_ context.Context, ref ProjectRef) (Target, error) {
		if ref.ProjectID != "proj-1" {
			return Target{}, ErrUnknownProject
		}
		return Target{Cwd: root}, nil
	}, Caps{})
	if !local.CanSearch() {
		t.Fatal("LocalHost does not serve files.search")
	}
	result, err := local.SearchFiles(context.Background(), ProjectRef{ProjectID: "proj-1"}, "main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Paths) != 1 || result.Paths[0] != "main.go" {
		t.Fatalf("result = %+v", result)
	}
	if _, err := local.SearchFiles(context.Background(), ProjectRef{ProjectID: "other"}, "main", 0); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("unknown project = %v", err)
	}
	onBox := NewLocalHost("local", nil, func(context.Context, ProjectRef) (Target, error) {
		return Target{On: "box", Cwd: root}, nil
	}, Caps{})
	if _, err := onBox.SearchFiles(context.Background(), ProjectRef{ProjectID: "proj-1"}, "main", 0); !errors.Is(err, ErrUnknownProject) {
		t.Fatalf("remote-machine target = %v, want ErrUnknownProject", err)
	}
}

func TestHostParityVersions(t *testing.T) {
	if HostAPIVersion != 7 {
		t.Fatalf("HostAPIVersion = %d, want 7", HostAPIVersion)
	}
	if HostReadAPIVersion != 3 || HostWriteAPIVersion != 4 || HostChatCommandsAPIVersion != 5 || HostTunnelAPIVersion != 6 {
		t.Fatalf("older versions moved: read=%d write=%d commands=%d tunnel=%d",
			HostReadAPIVersion, HostWriteAPIVersion, HostChatCommandsAPIVersion, HostTunnelAPIVersion)
	}
	for name, version := range map[string]int{
		"capabilities": HostCapabilitiesAPIVersion,
		"restart":      HostChatRestartAPIVersion,
		"search":       HostFilesSearchAPIVersion,
	} {
		if version != 7 {
			t.Fatalf("%s version = %d, want 7", name, version)
		}
	}
	tunnelOnly := Caps{Version: HostTunnelAPIVersion}
	if tunnelOnly.HasCapabilities() || tunnelOnly.HasChatRestart() || tunnelOnly.HasFilesSearch() {
		t.Fatal("a tunnel-only host claims the parity capabilities")
	}
	current := Caps{Version: HostAPIVersion}
	if !current.HasCapabilities() || !current.HasChatRestart() || !current.HasFilesSearch() {
		t.Fatal("this build does not announce its parity capabilities")
	}
	if (Caps{Version: HostReadAPIVersion}).Outdated() {
		t.Fatal("HostReadAPIVersion reports itself outdated")
	}
}
