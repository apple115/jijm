package remote

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	githubpkg "jijm/internal/github"
	"jijm/internal/host"
)

// domainsHostRunner answers the gh and git commands one GitHub snapshot runs,
// so the server test needs no real gh.
type domainsHostRunner struct{}

func (domainsHostRunner) Run(_ context.Context, _ string, argv []string) (githubpkg.Result, error) {
	line := strings.Join(argv, " ")
	ok := func(stdout string) (githubpkg.Result, error) { return githubpkg.Result{Stdout: stdout}, nil }
	switch {
	case strings.HasSuffix(argv[0], "git") && strings.Contains(line, " remote get-url origin"):
		return ok("git@github.com:o/repoA.git\n")
	case strings.HasSuffix(argv[0], "git") && strings.Contains(line, " branch --show-current"):
		return ok("main\n")
	case strings.HasSuffix(line, " api user"):
		return ok(`{"login":"octocat"}`)
	case strings.Contains(line, " pr list "):
		return ok("[]")
	case strings.Contains(line, " run list "):
		return ok("[]")
	case strings.Contains(line, " issue list "):
		return ok("[]")
	}
	return githubpkg.Result{Code: 1, Stderr: "unexpected " + line}, nil
}

// domainsTestBackend is the live-link fixture plus a LocalHost that serves
// every domain the host interface has, the way the desktop App does.
type domainsTestBackend struct {
	*fakeBackend
	local *host.LocalHost
}

func (b *domainsTestBackend) Host() host.Host { return b.local }

// TestServerServesHostDomains covers the one method table for Files and
// GitHub: every read the RemoteHost can ask for is registered and answers from
// LocalHost, with the wire's own result shapes.
func TestServerServesHostDomains(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := host.NewLocalHost("test", nil, func(context.Context, host.ProjectRef) (host.Target, error) {
		return host.Target{Cwd: root}, nil
	}, host.Caps{}).WithGitHub(host.GitHubDeps{
		Runner: func(string) host.GitHubRunner { return domainsHostRunner{} },
		NewClient: func(gitPath string, runner host.GitHubRunner, timeout time.Duration) host.GitHubClient {
			if runner == nil {
				runner = githubpkg.ExecRunner{}
			}
			return &githubpkg.Client{GitPath: gitPath, Runner: runner, Timeout: timeout}
		},
		FindGH:  func(string) (string, error) { return "/opt/gh", nil },
		FindGit: func() (string, error) { return "/usr/bin/git", nil },
		Timeout: time.Second,
	})
	backend := &domainsTestBackend{fakeBackend: newFakeBackend(), local: local}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "files.list", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("files.list failed: %+v", resp.Error)
	}
	var list FilesListResult
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Entries) != 2 || list.Entries[0].Name != "src" || !list.Entries[0].Dir {
		t.Fatalf("listing = %+v", list.Entries)
	}

	resp = client.request(t, "files.read", map[string]any{"project_id": "proj-1", "path": "README.md"})
	if !resp.OK {
		t.Fatalf("files.read failed: %+v", resp.Error)
	}
	var read FilesReadResult
	if err := json.Unmarshal(resp.Result, &read); err != nil {
		t.Fatal(err)
	}
	if read.Text != "# hello\n" || read.Path != "README.md" {
		t.Fatalf("read = %+v", read)
	}
	if read.Revision == "" {
		t.Fatal("the read carried no revision, so the wire cannot save")
	}

	// The host's own write: the revision checked by the read is the one the
	// save must present, and the file changes on the host's disk.
	resp = client.request(t, "files.save", map[string]any{
		"project_id": "proj-1", "path": "README.md", "text": "# saved\n", "revision": read.Revision,
	})
	if !resp.OK {
		t.Fatalf("files.save failed: %+v", resp.Error)
	}
	var saved FilesSaveResult
	if err := json.Unmarshal(resp.Result, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Revision == "" || saved.Revision == read.Revision {
		t.Fatalf("saved revision = %q", saved.Revision)
	}
	onDisk, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != "# saved\n" {
		t.Fatalf("disk = %q", onDisk)
	}
	stale := client.request(t, "files.save", map[string]any{
		"project_id": "proj-1", "path": "README.md", "text": "stale\n", "revision": read.Revision,
	})
	if stale.OK || stale.Error == nil || !strings.Contains(stale.Error.Message, "冲突") {
		t.Fatalf("stale files.save = %+v, want the conflict text", stale)
	}
	escape := client.request(t, "files.save", map[string]any{
		"project_id": "proj-1", "path": "../outside.txt", "text": "x", "revision": "rev",
	})
	if escape.OK || escape.Error == nil || escape.Error.Code != "bad_request" {
		t.Fatalf("escaping files.save = %+v, want bad_request", escape)
	}

	// A directory answers the wire's file_not_regular code, which the client
	// turns into a listing instead of an error.
	resp = client.request(t, "files.read", map[string]any{"project_id": "proj-1", "path": "src"})
	if resp.OK || resp.Error == nil || resp.Error.Code != ErrorCodeFileNotRegular {
		t.Fatalf("directory read = %+v, want %s", resp, ErrorCodeFileNotRegular)
	}

	resp = client.request(t, "dir.list", map[string]any{"path": root})
	if !resp.OK {
		t.Fatalf("dir.list failed: %+v", resp.Error)
	}
	var dir DirListResult
	if err := json.Unmarshal(resp.Result, &dir); err != nil {
		t.Fatal(err)
	}
	if dir.Path != root || len(dir.Entries) != 2 {
		t.Fatalf("dir list = %+v", dir)
	}
	resp = client.request(t, "github.snapshot", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("github.snapshot failed: %+v", resp.Error)
	}
	var snap GitHubSnapshotResult
	if err := json.Unmarshal(resp.Result, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Login != "octocat" || snap.Repo.Remote != "o/repoA" || snap.Repo.Branch != "main" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.ErrCode != "" || snap.Error != "" {
		t.Fatalf("fatal state = %q %q", snap.ErrCode, snap.Error)
	}
}

// noFilesBackend is a fixture that predates host-side Files reads; the method
// must answer unsupported instead of reading this machine.
type noFilesBackend struct{ Backend }

// TestFilesUnsupportedWithoutHostOrFixture keeps the fixture contract: a
// backend with neither a host nor FilesBackend answers unsupported.
func TestFilesUnsupportedWithoutHostOrFixture(t *testing.T) {
	fake := newFakeBackend()
	srv, device, certPEM := newTestServerWith(t, noFilesBackend{fake})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	for _, method := range []string{"files.list", "files.read", "files.save"} {
		resp := client.request(t, method, map[string]any{"project_id": "proj-1", "path": "a.go", "dir": "", "text": "x", "revision": "rev"})
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
			t.Fatalf("%s = %+v, want unsupported", method, resp)
		}
	}
}

// TestHostDomainsRespectProjectBoundary keeps the server-side boundary for the
// new domains: a path that escapes the project never reaches the filesystem.
func TestHostDomainsRespectProjectBoundary(t *testing.T) {
	root := t.TempDir()
	local := host.NewLocalHost("test", nil, func(context.Context, host.ProjectRef) (host.Target, error) {
		return host.Target{Cwd: root}, nil
	}, host.Caps{})
	backend := &domainsTestBackend{fakeBackend: newFakeBackend(), local: local}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, bad := range []string{"../outside", "/etc/passwd"} {
		resp := client.request(t, "files.read", map[string]any{"project_id": "proj-1", "path": bad})
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("files.read(%q) = %+v, want bad_request", bad, resp)
		}
	}
}
