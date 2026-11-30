package remote

import (
	"encoding/json"
	"testing"
)

// TestServerGitHubSnapshot covers the host-read snapshot RPC: the project id
// and optional repository reach the backend, and every section of the answer
// crosses the wire unchanged.
func TestServerGitHubSnapshot(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.githubSnapshot = GitHubSnapshotResult{
		ProjectID: "proj-1",
		Repo: GitHubRepo{
			Name: "repoA", Path: "/work/repoA", Remote: "o/repoA",
			HasRemote: true, Branch: "feat/gh",
		},
		Login: "octocat",
		PR: &GitHubPullRequest{
			Number: 12, Title: "Fix the thing", State: "OPEN", Author: "ada",
			URL: "https://github.com/o/repoA/pull/12", HeadRefName: "feat/gh",
			BaseRefName: "main", UpdatedAtMS: 1762764001000,
			Checks: []GitHubCheck{{Name: "CI", Bucket: "pass"}},
		},
		Checks: []GitHubCheck{{
			Name: "CI", State: "SUCCESS", Bucket: "pass", Event: "push",
			Workflow: "ci", Branch: "feat/gh", Link: "https://ci.example/1",
		}},
		Runs: []GitHubRun{{
			ID: 99, Name: "CI", DisplayTitle: "Fix the thing", Branch: "feat/gh",
			Status: "completed", Conclusion: "success", Event: "push",
			CreatedAtMS: 1762764001000, URL: "https://github.com/o/repoA/actions/runs/99",
		}},
		Issues: []GitHubIssue{{
			Number: 7, Title: "Crash on empty sync", URL: "https://github.com/o/repoA/issues/7",
			Labels: []string{"bug"}, Comments: 3, UpdatedAtMS: 1762764001000,
		}},
		BranchPushed: true,
		PushChecked:  true,
		RunsErr:      "actions unavailable",
	}
	backend.mu.Unlock()

	resp := client.request(t, "github.snapshot", map[string]any{
		"project_id": "proj-1", "repo": "/work/repoA",
	})
	if !resp.OK {
		t.Fatalf("github.snapshot failed: %+v", resp.Error)
	}
	var snap GitHubSnapshotResult
	if err := json.Unmarshal(resp.Result, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.ProjectID != "proj-1" {
		t.Fatalf("project = %q", snap.ProjectID)
	}
	if snap.Repo != (GitHubRepo{
		Name: "repoA", Path: "/work/repoA", Remote: "o/repoA",
		HasRemote: true, Branch: "feat/gh",
	}) {
		t.Fatalf("repo = %+v", snap.Repo)
	}
	if snap.Login != "octocat" || snap.PR == nil || snap.PR.Number != 12 ||
		snap.PR.UpdatedAtMS != 1762764001000 || snap.PR.HeadRefName != "feat/gh" {
		t.Fatalf("login = %q pr = %+v", snap.Login, snap.PR)
	}
	if len(snap.Checks) != 1 || snap.Checks[0].Bucket != "pass" || snap.Checks[0].Workflow != "ci" {
		t.Fatalf("checks = %+v", snap.Checks)
	}
	if len(snap.Runs) != 1 || snap.Runs[0].ID != 99 || snap.Runs[0].CreatedAtMS != 1762764001000 {
		t.Fatalf("runs = %+v", snap.Runs)
	}
	if len(snap.Issues) != 1 || snap.Issues[0].Comments != 3 ||
		len(snap.Issues[0].Labels) != 1 || snap.Issues[0].Labels[0] != "bug" {
		t.Fatalf("issues = %+v", snap.Issues)
	}
	if !snap.BranchPushed || !snap.PushChecked || snap.RunsErr != "actions unavailable" {
		t.Fatalf("push/errors = %+v", snap)
	}
	backend.mu.Lock()
	calls := append([]githubSnapshotCall(nil), backend.githubSnapshotCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != (githubSnapshotCall{projectID: "proj-1", repo: "/work/repoA"}) {
		t.Fatalf("github.snapshot calls = %+v", calls)
	}

	// An empty repo means the project root and must reach the backend as "".
	resp = client.request(t, "github.snapshot", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("root github.snapshot failed: %+v", resp.Error)
	}
	backend.mu.Lock()
	calls = append([]githubSnapshotCall(nil), backend.githubSnapshotCalls...)
	backend.mu.Unlock()
	if len(calls) != 2 || calls[1] != (githubSnapshotCall{projectID: "proj-1", repo: ""}) {
		t.Fatalf("root calls = %+v", calls)
	}
}

// TestServerGitHubSnapshotCarriesHostErrorsInResult proves the fatal host
// states travel inside a successful answer instead of as transport errors.
func TestServerGitHubSnapshotCarriesHostErrorsInResult(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.githubSnapshot = GitHubSnapshotResult{
		ProjectID: "proj-1",
		Repo:      GitHubRepo{Name: "repoA", Path: "/work/repoA"},
		ErrCode:   "gh_missing",
		Error:     "workspace 上未找到 gh；请在主机安装 GitHub CLI",
	}
	backend.mu.Unlock()

	resp := client.request(t, "github.snapshot", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("github.snapshot failed: %+v", resp.Error)
	}
	var snap GitHubSnapshotResult
	if err := json.Unmarshal(resp.Result, &snap); err != nil {
		t.Fatal(err)
	}
	if snap.ErrCode != "gh_missing" || snap.Error == "" {
		t.Fatalf("fatal state = %+v", snap)
	}
	if snap.Repo.Path != "/work/repoA" {
		t.Fatalf("repo was dropped with the fatal state: %+v", snap.Repo)
	}
}

// TestServerGitHubSnapshotErrors covers the dispatch contract: a missing
// project id is a bad request, and backend failures keep their protocol code.
func TestServerGitHubSnapshotErrors(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "github.snapshot", map[string]any{})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing project response = %+v", resp)
	}

	backend.mu.Lock()
	backend.githubSnapshotErr = ErrUnknownProject
	backend.mu.Unlock()
	resp = client.request(t, "github.snapshot", map[string]any{"project_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
		t.Fatalf("unknown project response = %+v", resp)
	}

	backend.mu.Lock()
	backend.githubSnapshotErr = ErrGitRepoInvalid
	backend.mu.Unlock()
	resp = client.request(t, "github.snapshot", map[string]any{
		"project_id": "proj-1", "repo": "/elsewhere/repo",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("invalid repo response = %+v", resp)
	}
}

// noGitHubBackend is a Backend that predates host-side GitHub reads; the new
// method must answer unsupported instead of guessing on the client machine.
type noGitHubBackend struct{ Backend }

func TestServerGitHubSnapshotUnsupportedBackend(t *testing.T) {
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
	}, noGitHubBackend{newFakeBackend()}, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "github.snapshot", map[string]any{"project_id": "proj-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("snapshot response = %+v, want unsupported", resp)
	}
}

func TestServerGitHubPRCommitValidatesHash(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "github.prCommit", map[string]any{
		"project_id": "proj-1", "hash": "abc/../x",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("bad hash = %+v, want bad_request", resp)
	}
}
