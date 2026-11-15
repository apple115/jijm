package remote

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestServerGitStatus(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "git.status", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("git.status failed: %+v", resp.Error)
	}
	var status GitStatusResult
	if err := json.Unmarshal(resp.Result, &status); err != nil {
		t.Fatal(err)
	}
	if status.ProjectID != "proj-1" || status.Branch != "feat/mobile-delta" || status.Changed != 1 {
		t.Fatalf("status = %+v", status)
	}
	if len(status.Entries) != 1 || status.Entries[0] != (GitEntry{X: " ", Y: "M", Path: "internal/remote/server.go"}) {
		t.Fatalf("entries = %+v", status.Entries)
	}
	if status.Stat.Text == "" || status.Stat.Truncated || status.Error != "" {
		t.Fatalf("status = %+v", status)
	}
	if len(status.Log) != 1 || status.Log[0].Hash != "abc1234" || status.Log[0].TimeMS != 1700000000000 {
		t.Fatalf("log = %+v", status.Log)
	}
}

func TestServerGitDiff(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "git.diff", map[string]any{
		"project_id": "proj-1",
		"entry": map[string]any{
			"x": " ", "y": "M", "path": "internal/remote/server.go", "orig": "",
		},
	})
	if !resp.OK {
		t.Fatalf("git.diff failed: %+v", resp.Error)
	}
	var diff GitFileDiffResult
	if err := json.Unmarshal(resp.Result, &diff); err != nil {
		t.Fatal(err)
	}
	if diff.Path != "internal/remote/server.go" || diff.Untracked || diff.Error != "" {
		t.Fatalf("diff = %+v", diff)
	}
	if diff.Work.Text != "@@ -1 +1 @@\n-old\n+new\n" || diff.Staged.Text != "" {
		t.Fatalf("diff sections = %+v", diff)
	}
	backend.mu.Lock()
	calls := append([]GitEntry(nil), backend.gitDiffCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != (GitEntry{X: " ", Y: "M", Path: "internal/remote/server.go"}) {
		t.Fatalf("diff calls = %+v", calls)
	}

	resp = client.request(t, "git.diff", map[string]any{})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing project_id response = %+v", resp)
	}
}

func TestServerGitUnknownProject(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	backend.mu.Lock()
	backend.gitStatusErr = ErrUnknownProject
	backend.gitDiffErr = ErrUnknownProject
	backend.mu.Unlock()

	resp := client.request(t, "git.status", map[string]any{"project_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("status response = %+v", resp)
	}
	resp = client.request(t, "git.diff", map[string]any{
		"project_id": "missing",
		"entry":      map[string]any{"x": " ", "y": "M", "path": "a.go"},
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("diff response = %+v", resp)
	}
}

// TestServerGitDoesNotBlockChat proves a Git read runs off the read loop:
// chat.open still answers on the same connection while GitStatus is blocked.
func TestServerGitDoesNotBlockChat(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	gate := make(chan struct{})
	backend.mu.Lock()
	backend.gitStatusGate = gate
	backend.mu.Unlock()

	client.nextID++
	gitID := client.nextID
	raw, err := json.Marshal(map[string]any{
		"id":     gitID,
		"method": "git.status",
		"params": map[string]any{"project_id": "proj-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.writeFrame(t, raw)

	resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.open while git pending failed: %+v", resp.Error)
	}

	close(gate)
	deadline := time.Now().Add(5 * time.Second)
	for {
		msg := client.readMessage(t, time.Until(deadline))
		if msg.Event != "" || msg.ID != gitID {
			continue
		}
		if !msg.OK {
			t.Fatalf("git.status failed after the gate opened: %+v", msg.Error)
		}
		break
	}
}

// TestServerGitRepos covers the discovery RPC: a valid project returns the
// container's repository roots, a missing id is a bad request, and a backend
// error keeps its protocol code.
func TestServerGitRepos(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.gitRepos = GitReposResult{
		ProjectID: "proj-1", Root: "/work",
		Paths: []string{"/work/repoA", "/work/repoB"},
	}
	backend.mu.Unlock()

	resp := client.request(t, "git.repos", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("git.repos failed: %+v", resp.Error)
	}
	var repos GitReposResult
	if err := json.Unmarshal(resp.Result, &repos); err != nil {
		t.Fatal(err)
	}
	if repos.ProjectID != "proj-1" || repos.Root != "/work" {
		t.Fatalf("repos = %+v", repos)
	}
	if len(repos.Paths) != 2 || repos.Paths[0] != "/work/repoA" || repos.Paths[1] != "/work/repoB" {
		t.Fatalf("paths = %+v", repos.Paths)
	}
	backend.mu.Lock()
	calls := append([]string(nil), backend.gitReposCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != "proj-1" {
		t.Fatalf("git.repos calls = %+v", calls)
	}

	resp = client.request(t, "git.repos", map[string]any{})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing project response = %+v", resp)
	}

	backend.mu.Lock()
	backend.gitReposErr = ErrUnknownProject
	backend.mu.Unlock()
	resp = client.request(t, "git.repos", map[string]any{"project_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("unknown project response = %+v", resp)
	}
}

// TestServerGitReposClampsPaths proves a large repository list still fits one
// encrypted frame: the tail is dropped and the reply is marked limited.
func TestServerGitReposClampsPaths(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	paths := make([]string, 128)
	for i := range paths {
		paths[i] = "/work/" + strings.Repeat("a", 10<<10) + string(rune('a'+i%26))
	}
	backend.mu.Lock()
	backend.gitRepos = GitReposResult{ProjectID: "proj-1", Root: "/work", Paths: paths}
	backend.mu.Unlock()

	resp := client.request(t, "git.repos", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("git.repos failed: %+v", resp.Error)
	}
	var repos GitReposResult
	if err := json.Unmarshal(resp.Result, &repos); err != nil {
		t.Fatal(err)
	}
	if repos.Paths == nil {
		t.Fatal("clamped paths decoded as null")
	}
	if !repos.Limited || len(repos.Paths) == 0 || len(repos.Paths) >= len(paths) {
		t.Fatalf("limited=%v paths=%d, want a non-empty clamped list below %d", repos.Limited, len(repos.Paths), len(paths))
	}
	if repos.Root != "/work" || repos.ProjectID != "proj-1" {
		t.Fatalf("clamped identity = %+v", repos)
	}
}

// noGitReposBackend is a Backend that predates repository discovery; the new
// methods must answer unsupported instead of guessing.
type noGitReposBackend struct{ Backend }

func TestServerGitReposUnsupportedBackend(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, noGitReposBackend{}, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "git.repos", map[string]any{"project_id": "proj-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("repos response = %+v, want unsupported", resp)
	}

	resp = client.request(t, "git.status", map[string]any{"project_id": "proj-1", "repo": "/work/repoA"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("repo status response = %+v, want unsupported", resp)
	}

	// The commit patch is a newer optional method; a backend without it must
	// say unsupported so the client keeps its history read-only.
	resp = client.request(t, "git.commit", map[string]any{"project_id": "proj-1", "hash": "abc1234"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("commit response = %+v, want unsupported", resp)
	}
}

// TestServerGitStatusWithRepo proves the optional repo is forwarded to the
// repo-aware backend method while the bare request keeps the old one.
func TestServerGitStatusWithRepo(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.gitRepoStatus = GitStatusResult{
		ProjectID: "proj-1", Branch: "repo-branch",
		Entries: []GitEntry{{X: " ", Y: "M", Path: "b.go"}},
	}
	backend.mu.Unlock()

	resp := client.request(t, "git.status", map[string]any{
		"project_id": "proj-1", "repo": "/work/repoB",
	})
	if !resp.OK {
		t.Fatalf("git.status with repo failed: %+v", resp.Error)
	}
	var status GitStatusResult
	if err := json.Unmarshal(resp.Result, &status); err != nil {
		t.Fatal(err)
	}
	if status.Branch != "repo-branch" {
		t.Fatalf("status = %+v, want the repo-aware reply", status)
	}
	backend.mu.Lock()
	calls := append([]gitRepoCall(nil), backend.gitRepoStatusCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != (gitRepoCall{projectID: "proj-1", repo: "/work/repoB"}) {
		t.Fatalf("repo status calls = %+v", calls)
	}

	// Without repo the old backend method still answers.
	resp = client.request(t, "git.status", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("plain git.status failed: %+v", resp.Error)
	}
	if err := json.Unmarshal(resp.Result, &status); err != nil {
		t.Fatal(err)
	}
	if status.Branch != "feat/mobile-delta" {
		t.Fatalf("plain status = %+v, want the legacy reply", status)
	}
}

// TestServerGitDiffWithRepo is the diff half of the repo-aware forwarding.
func TestServerGitDiffWithRepo(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.gitRepoDiff = GitFileDiffResult{Path: "b.go", Work: GitText{Text: "repo patch\n"}}
	backend.mu.Unlock()

	resp := client.request(t, "git.diff", map[string]any{
		"project_id": "proj-1",
		"repo":       "/work/repoB",
		"entry":      map[string]any{"x": " ", "y": "M", "path": "b.go"},
	})
	if !resp.OK {
		t.Fatalf("git.diff with repo failed: %+v", resp.Error)
	}
	var diff GitFileDiffResult
	if err := json.Unmarshal(resp.Result, &diff); err != nil {
		t.Fatal(err)
	}
	if diff.Path != "b.go" || diff.Work.Text != "repo patch\n" {
		t.Fatalf("diff = %+v", diff)
	}
	backend.mu.Lock()
	calls := append([]gitRepoCall(nil), backend.gitRepoDiffCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != (gitRepoCall{projectID: "proj-1", repo: "/work/repoB"}) {
		t.Fatalf("repo diff calls = %+v", calls)
	}
}

func TestServerGitStatusCapsText(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// The cut lands in the middle of a multi-byte rune; the clamped text
	// must stop at the boundary before it.
	text := strings.Repeat("a", maxGitTextBytes-1) + "é" + strings.Repeat("b", 1024)
	backend.mu.Lock()
	backend.gitStatus.Stat = GitText{Text: text}
	backend.mu.Unlock()

	resp := client.request(t, "git.status", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("git.status failed: %+v", resp.Error)
	}
	var status GitStatusResult
	if err := json.Unmarshal(resp.Result, &status); err != nil {
		t.Fatal(err)
	}
	if !status.Stat.Truncated {
		t.Fatal("oversize stat was not marked truncated")
	}
	if len(status.Stat.Text) > maxGitTextBytes {
		t.Fatalf("stat text is %d bytes", len(status.Stat.Text))
	}
	if !utf8.ValidString(status.Stat.Text) {
		t.Fatal("stat text split a UTF-8 rune")
	}
	if status.Stat.Text != text[:maxGitTextBytes-1] {
		t.Fatalf("stat text ended at %d, want the rune boundary at %d", len(status.Stat.Text), maxGitTextBytes-1)
	}
}

// TestServerGitCommit covers the commit patch RPC: a valid repository and
// hash reach the backend with the panel's context height, an invalid
// repository keeps its bad_request code, and an unknown project keeps
// unknown_project.
func TestServerGitCommit(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.gitCommit = GitCommitResult{
		ProjectID: "proj-1",
		Hash:      "abc1234",
		Patch:     GitText{Text: "@@ -1 +1 @@\n-old\n+new\n"},
	}
	backend.mu.Unlock()

	resp := client.request(t, "git.commit", map[string]any{
		"project_id": "proj-1", "repo": "/work/repoA", "hash": "abc1234", "context": 10,
	})
	if !resp.OK {
		t.Fatalf("git.commit failed: %+v", resp.Error)
	}
	var commit GitCommitResult
	if err := json.Unmarshal(resp.Result, &commit); err != nil {
		t.Fatal(err)
	}
	if commit.Hash != "abc1234" || commit.Patch.Text != "@@ -1 +1 @@\n-old\n+new\n" || commit.Error != "" {
		t.Fatalf("commit = %+v", commit)
	}
	backend.mu.Lock()
	calls := append([]gitCommitCall(nil), backend.gitCommitCalls...)
	backend.mu.Unlock()
	want := gitCommitCall{projectID: "proj-1", repo: "/work/repoA", hash: "abc1234", context: 10}
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("commit calls = %+v, want %+v", calls, want)
	}

	// A hash that is not a commit id never reaches git.
	for _, hash := range []string{"", "--output=/tmp/x", "not-a-hash"} {
		resp = client.request(t, "git.commit", map[string]any{
			"project_id": "proj-1", "hash": hash,
		})
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("hash %q response = %+v, want bad_request", hash, resp)
		}
	}

	backend.mu.Lock()
	backend.gitCommitErr = ErrGitRepoInvalid
	backend.mu.Unlock()
	resp = client.request(t, "git.commit", map[string]any{
		"project_id": "proj-1", "repo": "/elsewhere/repo", "hash": "abc1234",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("invalid repo response = %+v, want bad_request", resp)
	}

	backend.mu.Lock()
	backend.gitCommitErr = ErrUnknownProject
	backend.mu.Unlock()
	resp = client.request(t, "git.commit", map[string]any{
		"project_id": "missing", "hash": "abc1234",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("unknown project response = %+v, want unknown_project", resp)
	}
}

// TestServerGitCommitCapsText proves an oversize commit patch still fits one
// encrypted frame and is marked truncated.
func TestServerGitCommitCapsText(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	text := strings.Repeat("a", maxGitTextBytes-1) + "é" + strings.Repeat("b", 1024)
	backend.mu.Lock()
	backend.gitCommit = GitCommitResult{ProjectID: "proj-1", Hash: "abc1234", Patch: GitText{Text: text}}
	backend.mu.Unlock()

	resp := client.request(t, "git.commit", map[string]any{
		"project_id": "proj-1", "hash": "abc1234",
	})
	if !resp.OK {
		t.Fatalf("git.commit failed: %+v", resp.Error)
	}
	var commit GitCommitResult
	if err := json.Unmarshal(resp.Result, &commit); err != nil {
		t.Fatal(err)
	}
	if !commit.Patch.Truncated {
		t.Fatal("oversize patch was not marked truncated")
	}
	if len(commit.Patch.Text) > maxGitTextBytes || !utf8.ValidString(commit.Patch.Text) {
		t.Fatalf("patch text is %d bytes and valid=%v", len(commit.Patch.Text), utf8.ValidString(commit.Patch.Text))
	}
	if commit.Patch.Text != text[:maxGitTextBytes-1] {
		t.Fatalf("patch text ended at %d, want the rune boundary at %d", len(commit.Patch.Text), maxGitTextBytes-1)
	}
}
