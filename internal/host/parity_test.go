package host

import (
	"context"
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

func TestRemoteParityRoundTrip(t *testing.T) {
	link := &parityLink{handler: func(method string, params map[string]any, result any) error {
		switch method {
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

func TestRemoteParityRefusesOldHost(t *testing.T) {
	link := &parityLink{}
	old := NewRemoteHost("box", link, Caps{Version: HostChatRestartAPIVersion - 1, Domains: DomainsAll})
	ctx := context.Background()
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
	if HostAPIVersion != 14 {
		t.Fatalf("HostAPIVersion = %d, want 14", HostAPIVersion)
	}
	if HostChatTerminalsAPIVersion != 13 {
		t.Fatalf("HostChatTerminalsAPIVersion = %d, want 13", HostChatTerminalsAPIVersion)
	}
	if HostGitExtrasAPIVersion != 11 || HostGitHubSearchAPIVersion != 11 {
		t.Fatalf("extras versions = %d/%d, want 11", HostGitExtrasAPIVersion, HostGitHubSearchAPIVersion)
	}
	if HostPreviewProxyAPIVersion != 10 {
		t.Fatalf("HostPreviewProxyAPIVersion = %d, want 10", HostPreviewProxyAPIVersion)
	}
	if HostReadAPIVersion != 3 || HostWriteAPIVersion != 4 || HostChatCommandsAPIVersion != 5 || HostTunnelAPIVersion != 6 {
		t.Fatalf("older versions moved: read=%d write=%d commands=%d tunnel=%d",
			HostReadAPIVersion, HostWriteAPIVersion, HostChatCommandsAPIVersion, HostTunnelAPIVersion)
	}
	for name, version := range map[string]int{
		"restart": HostChatRestartAPIVersion,
		"search":  HostFilesSearchAPIVersion,
	} {
		if version != 7 {
			t.Fatalf("%s version = %d, want 7", name, version)
		}
	}
	if HostChatBtwAPIVersion != 8 {
		t.Fatalf("btw version = %d, want 8", HostChatBtwAPIVersion)
	}
	tunnelOnly := Caps{Version: HostTunnelAPIVersion}
	if tunnelOnly.HasChatRestart() || tunnelOnly.HasFilesSearch() || tunnelOnly.HasChatBtw() {
		t.Fatal("a tunnel-only host claims newer capabilities")
	}
	v7 := Caps{Version: HostChatRestartAPIVersion}
	if v7.HasChatBtw() {
		t.Fatal("v7 host should not claim HasChatBtw")
	}
	v12 := Caps{Version: HostSchedulesAPIVersion}
	if v12.HasChatTerminals() {
		t.Fatal("v12 host should not claim HasChatTerminals")
	}
	current := Caps{Version: HostAPIVersion}
	if !current.HasChatRestart() || !current.HasFilesSearch() || !current.HasChatBtw() || !current.HasPreviewProxy() || !current.HasChatTerminals() {
		t.Fatal("this build does not announce its capabilities")
	}
	if !current.HasGitExtras() || !current.HasGitHubSearch() {
		t.Fatal("this build does not announce the Git/GitHub extras")
	}
	if (Caps{Version: HostReadAPIVersion}).Outdated() {
		t.Fatal("HostReadAPIVersion reports itself outdated")
	}
}
