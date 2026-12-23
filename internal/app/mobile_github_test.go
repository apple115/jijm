package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

func appGitHubSnapshot(a *App, projectID, repo string) (remote.GitHubSnapshotResult, error) {
	return a.Host().GitHub().Snapshot(context.Background(), host.ProjectRef{ProjectID: projectID}, repo)
}

const (
	testHostGH  = "/opt/homebrew/bin/gh"
	testHostGit = "/usr/bin/git"
)

// stubHostGitHubTools replaces the host's executable resolution so a test
// describes a machine without touching this one's PATH. The gh resolver
// asserts the host path is never taken from the client's settings.
func stubHostGitHubTools(t *testing.T, ghPath, gitPath string, ghErr, gitErr error) {
	t.Helper()
	oldGH, oldGit := hostFindGH, hostFindGit
	hostFindGH = func(configured string) (string, error) {
		if configured != "" {
			t.Errorf("host gh resolved with a configured path %q", configured)
		}
		return ghPath, ghErr
	}
	hostFindGit = func() (string, error) { return gitPath, gitErr }
	t.Cleanup(func() { hostFindGH, hostFindGit = oldGH, oldGit })
}

const testGitHubPRJSON = `[{
	"number": 12, "title": "Fix the thing", "state": "OPEN", "isDraft": false,
	"author": {"login": "ada"},
	"url": "https://github.com/o/repoA/pull/12",
	"updatedAt": "2026-11-13T10:00:00Z",
	"headRefName": "feat/gh", "baseRefName": "main",
	"statusCheckRollup": []
}]`

const testGitHubChecksJSON = `[{
	"name": "CI", "state": "SUCCESS", "bucket": "pass", "event": "push",
	"workflow": "ci", "link": "https://ci.example/1"
}]`

const testGitHubRunsJSON = `[{
	"databaseId": 99, "displayTitle": "Fix the thing", "workflowName": "CI",
	"headBranch": "feat/gh", "status": "completed", "conclusion": "success",
	"event": "push", "createdAt": "2026-11-12T09:00:00Z",
	"url": "https://github.com/o/repoA/actions/runs/99"
}]`

const testGitHubIssuesJSON = `[{
	"number": 7, "title": "Crash on empty sync",
	"url": "https://github.com/o/repoA/issues/7",
	"labels": [{"name": "bug"}], "comments": 3,
	"updatedAt": "2026-11-11T08:00:00Z"
}]`

// githubSnapshotExec answers a whole host snapshot by argv. prChecksErr makes
// the detailed checks read fail after the rollup succeeded.
func githubSnapshotExec(prChecksErr string) *scriptedExecClient {
	return &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case spec.Argv[0] == "git":
			return execOK(spec.Cwd + "\n")
		case strings.HasPrefix(line, testHostGit+" -C ") && strings.Contains(line, " remote get-url origin"):
			return execOK("git@github.com:o/repoA.git\n")
		case strings.HasPrefix(line, testHostGit+" -C ") && strings.Contains(line, " branch --show-current"):
			return execOK("feat/gh\n")
		case line == testHostGH+" api user":
			return execOK(`{"login":"octocat"}`)
		case strings.Contains(line, " pr list "):
			return execOK(testGitHubPRJSON)
		case strings.Contains(line, " pr checks "):
			if prChecksErr != "" {
				return hc.ExecResult{Code: testCode(1), Stderr: prChecksErr}
			}
			return execOK(testGitHubChecksJSON)
		case strings.Contains(line, " run list "):
			return execOK(testGitHubRunsJSON)
		case strings.Contains(line, " issue list "):
			return execOK(testGitHubIssuesJSON)
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}
}

// TestMobileGitHubSnapshotProjection pins one complete host read: the repo is
// inspected with the host's git, gh runs with the host's own gh, and every
// section lands in the wire result.
func TestMobileGitHubSnapshotProjection(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
	a := remoteGitTestApp(t)
	a.cfg.GitHubPath = "/client/only/gh"
	exec := githubSnapshotExec("")
	a.execOverride = exec

	snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ProjectID != "proj-1" {
		t.Fatalf("project = %q", snap.ProjectID)
	}
	if snap.Repo != (remote.GitHubRepo{
		Name: "repoA", Path: "/work/repoA", Remote: "o/repoA",
		HasRemote: true, Branch: "feat/gh",
	}) {
		t.Fatalf("repo = %+v", snap.Repo)
	}
	if snap.ErrCode != "" || snap.Error != "" {
		t.Fatalf("fatal state = %q %q", snap.ErrCode, snap.Error)
	}
	if snap.Login != "octocat" || snap.PR == nil || snap.PR.Number != 12 {
		t.Fatalf("login = %q pr = %+v", snap.Login, snap.PR)
	}
	wantUpdated := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC).UnixMilli()
	if snap.PR.UpdatedAtMS != wantUpdated || snap.PR.Author != "ada" ||
		snap.PR.HeadRefName != "feat/gh" || snap.PR.BaseRefName != "main" {
		t.Fatalf("pr = %+v, want updated %d", snap.PR, wantUpdated)
	}
	if len(snap.Checks) != 1 || snap.Checks[0].Bucket != "pass" ||
		snap.Checks[0].Workflow != "ci" || snap.Checks[0].Branch != "feat/gh" {
		t.Fatalf("checks = %+v", snap.Checks)
	}
	if len(snap.Runs) != 1 || snap.Runs[0].ID != 99 || snap.Runs[0].Name != "CI" ||
		snap.Runs[0].CreatedAtMS != time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("runs = %+v", snap.Runs)
	}
	if len(snap.Issues) != 1 || snap.Issues[0].Number != 7 ||
		snap.Issues[0].Comments != 3 || len(snap.Issues[0].Labels) != 1 {
		t.Fatalf("issues = %+v", snap.Issues)
	}
	if !snap.BranchPushed || !snap.PushChecked {
		t.Fatalf("push state = %+v", snap)
	}
	if snap.PRErr != "" || snap.ChecksErr != "" || snap.RunsErr != "" || snap.IssuesErr != "" {
		t.Fatalf("section errors = %+v", snap)
	}

	if len(exec.specs) < 7 {
		t.Fatalf("commands = %d, want the whole snapshot", len(exec.specs))
	}
	for _, spec := range exec.specs {
		if spec.Argv[0] == a.cfg.GitHubPath {
			t.Fatalf("client gh path reached the host: %+v", spec)
		}
		if spec.Cwd != "" && spec.Cwd != "/work/repoA" {
			t.Fatalf("command ran outside the chosen repository: %+v", spec)
		}
		if spec.On != "" {
			t.Fatalf("local project reached hc with %q", spec.On)
		}
	}
}

// TestMobileGitHubSnapshotProjectRoot reads the project path itself when no
// repository is named.
func TestMobileGitHubSnapshotProjectRoot(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
	a := remoteGitTestApp(t)
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case strings.HasPrefix(line, testHostGit+" -C ") && strings.Contains(line, " remote get-url origin"):
			return execOK("https://github.com/o/work.git\n")
		case strings.HasPrefix(line, testHostGit+" -C ") && strings.Contains(line, " branch --show-current"):
			return execOK("main\n")
		case line == testHostGH+" api user":
			return execOK(`{"login":"octocat"}`)
		case strings.Contains(line, " pr list "):
			return execOK(`[]`)
		case strings.Contains(line, " run list "), strings.Contains(line, " issue list "):
			return execOK(`[]`)
		case strings.Contains(line, " ls-remote "):
			return hc.ExecResult{Code: testCode(2)}
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}

	snap, err := appGitHubSnapshot(a, "proj-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Repo.Path != "/work" || snap.Repo.Name != "work" || snap.Repo.Remote != "o/work" {
		t.Fatalf("repo = %+v", snap.Repo)
	}
	if !snap.PushChecked || snap.BranchPushed || snap.PushErr != "" {
		t.Fatalf("push state = %+v, want a checked, unpushed branch", snap)
	}
}

// TestMobileGitHubSnapshotGHMissing keeps a missing host gh in the result,
// names the host, and never falls back to the client's gh settings.
func TestMobileGitHubSnapshotGHMissing(t *testing.T) {
	stubHostGitHubTools(t, "", testHostGit, errors.New("未找到 gh；已搜索：PATH"), nil)
	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "workspace", Path: "/work"}}
	a.cfg.GitHubPath = "/client/bin/gh"
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case line == "git --version":
			return execOK("git version 2.50.0\n")
		case line == "gh --version":
			return hc.ExecResult{Code: testCode(1), Stderr: `exec: "gh": executable file not found in $PATH`}
		case strings.Contains(line, " remote get-url origin"):
			return execOK("git@github.com:o/repoA.git\n")
		case strings.Contains(line, " branch --show-current"):
			return execOK("main\n")
		case spec.Argv[0] == "git":
			return execOK(spec.Cwd + "\n")
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}
	a.execOverride = exec

	snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ErrCode != "gh_missing" {
		t.Fatalf("error code = %q, want gh_missing", snap.ErrCode)
	}
	if !strings.Contains(snap.Error, "workspace") {
		t.Fatalf("error = %q, want the host named", snap.Error)
	}
	if snap.Repo.Path != "/work/repoA" || snap.Repo.Remote != "o/repoA" {
		t.Fatalf("repo = %+v, want the inspected checkout", snap.Repo)
	}
	for _, spec := range exec.specs {
		if spec.Argv[0] == "/client/bin/gh" || strings.Contains(strings.Join(spec.Argv, " "), "api user") {
			t.Fatalf("client gh or a gh command ran: %+v", spec)
		}
		if spec.On != "workspace" {
			t.Fatalf("command reached the wrong machine: %+v", spec)
		}
	}
}

// TestMobileGitHubSnapshotNotLoggedIn keeps an unauthenticated host gh in the
// result and points at the host's own login command.
func TestMobileGitHubSnapshotNotLoggedIn(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "workspace", Path: "/work"}}
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case line == "git --version", line == "gh --version":
			return execOK("2.50.0\n")
		case strings.Contains(line, " remote get-url origin"):
			return execOK("git@github.com:o/repoA.git\n")
		case strings.Contains(line, " branch --show-current"):
			return execOK("main\n")
		case spec.Argv[0] == "git":
			return execOK(spec.Cwd + "\n")
		case line == "gh api user":
			return hc.ExecResult{
				Code:   testCode(1),
				Stderr: "To get started with GitHub CLI, please run: gh auth login",
			}
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}

	snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ErrCode != "not_logged_in" {
		t.Fatalf("error code = %q, want not_logged_in", snap.ErrCode)
	}
	if !strings.Contains(snap.Error, "workspace") || !strings.Contains(snap.Error, "gh auth login") {
		t.Fatalf("error = %q, want the host and the login command", snap.Error)
	}
}

// TestMobileGitHubSnapshotNoRemote answers no_remote without running gh.
func TestMobileGitHubSnapshotNoRemote(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "workspace", Path: "/work"}}
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case line == "git --version", line == "gh --version":
			return execOK("2.50.0\n")
		case strings.HasSuffix(line, " -C /work --version"):
			return execOK("git version 2.50.0\n")
		case strings.Contains(line, " remote get-url origin"):
			return hc.ExecResult{Code: testCode(2), Stderr: "error: No such remote 'origin'"}
		case strings.Contains(line, " branch --show-current"):
			return execOK("main\n")
		case spec.Argv[0] == "git":
			return execOK(spec.Cwd + "\n")
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}
	a.execOverride = exec

	snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ErrCode != "no_remote" {
		t.Fatalf("error code = %q, want no_remote", snap.ErrCode)
	}
	if snap.Repo.Remote != "" {
		t.Fatalf("remote = %q, want empty", snap.Repo.Remote)
	}
	if !strings.Contains(snap.Error, "workspace") {
		t.Fatalf("error = %q, want the host named", snap.Error)
	}
	for _, spec := range exec.specs {
		if spec.Argv[0] == testHostGH {
			t.Fatalf("gh ran for a checkout without a GitHub remote: %+v", spec)
		}
	}
}

// TestMobileGitHubSnapshotInvalidRepo proves the host boundary: a path
// outside the project is refused before git or gh runs.
func TestMobileGitHubSnapshotInvalidRepo(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK(spec.Cwd + "\n")
	}}
	a.execOverride = exec

	for _, repo := range []string{"/elsewhere/repo", "../repo", "repoA"} {
		if _, err := appGitHubSnapshot(a, "proj-1", repo); !errors.Is(err, remote.ErrGitRepoInvalid) {
			t.Fatalf("repo %q err = %v, want ErrGitRepoInvalid", repo, err)
		}
	}
	if len(exec.specs) != 0 {
		t.Fatalf("validation ran commands for a rejected path: %+v", exec.specs)
	}
	if _, err := appGitHubSnapshot(a, "missing", ""); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("unknown project err = %v", err)
	}
}

// TestMobileGitHubSnapshotRemoteTargetUsesBareTools pins the other-machine
// rule: this process's executable paths need not exist on the target, so a
// remote project runs bare gh and git and the target resolves them itself.
func TestMobileGitHubSnapshotRemoteTargetUsesBareTools(t *testing.T) {
	oldGH, oldGit := hostFindGH, hostFindGit
	hostFindGH = func(string) (string, error) {
		t.Error("a remote target resolved gh on this process")
		return testHostGH, nil
	}
	hostFindGit = func() (string, error) {
		t.Error("a remote target resolved git on this process")
		return testHostGit, nil
	}
	t.Cleanup(func() { hostFindGH, hostFindGit = oldGH, oldGit })

	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "workspace", Path: "/work"}}
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case line == "git --version":
			return execOK("git version 2.50.0\n")
		case line == "git rev-parse --show-toplevel":
			return execOK(spec.Cwd + "\n")
		case strings.HasPrefix(line, "git -C ") && strings.Contains(line, " remote get-url origin"):
			return execOK("git@github.com:o/repoA.git\n")
		case strings.HasPrefix(line, "git -C ") && strings.Contains(line, " branch --show-current"):
			return execOK("feat/gh\n")
		case line == "gh --version":
			return execOK("gh version 2.60.0\n")
		case line == "gh api user":
			return execOK(`{"login":"octocat"}`)
		case strings.Contains(line, " pr list "):
			return execOK(testGitHubPRJSON)
		case strings.Contains(line, " pr checks "):
			return execOK(testGitHubChecksJSON)
		case strings.Contains(line, " run list "):
			return execOK(testGitHubRunsJSON)
		case strings.Contains(line, " issue list "):
			return execOK(testGitHubIssuesJSON)
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}
	a.execOverride = exec

	snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ErrCode != "" || snap.Login != "octocat" || snap.Repo.Remote != "o/repoA" {
		t.Fatalf("snapshot = %+v", snap)
	}
	for _, spec := range exec.specs {
		if spec.On != "workspace" {
			t.Fatalf("command reached %q, want the project's machine: %+v", spec.On, spec)
		}
		if spec.Argv[0] != "git" && spec.Argv[0] != "gh" {
			t.Fatalf("remote argv[0] = %q, want the bare tool name: %+v", spec.Argv[0], spec)
		}
	}
}

// TestMobileGitHubSnapshotRemoteToolMissing keeps a bare command the target
// does not have in the result, not in the transport.
func TestMobileGitHubSnapshotRemoteToolMissing(t *testing.T) {
	oldGH, oldGit := hostFindGH, hostFindGit
	hostFindGH = func(string) (string, error) { t.Error("resolved gh locally"); return "", nil }
	hostFindGit = func() (string, error) { t.Error("resolved git locally"); return "", nil }
	t.Cleanup(func() { hostFindGH, hostFindGit = oldGH, oldGit })

	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "workspace", Path: "/work"}}
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case line == "git --version":
			return execOK("git version 2.50.0\n")
		case line == "git rev-parse --show-toplevel":
			return execOK(spec.Cwd + "\n")
		case strings.HasPrefix(line, "git -C ") && strings.Contains(line, " remote get-url origin"):
			return execOK("git@github.com:o/repoA.git\n")
		case strings.HasPrefix(line, "git -C ") && strings.Contains(line, " branch --show-current"):
			return execOK("main\n")
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}
	exec.errFn = func(spec hc.ExecSpec) error {
		if spec.Argv[0] == "gh" {
			return errors.New(`exec: "gh": executable file not found in $PATH`)
		}
		return nil
	}
	a.execOverride = exec

	snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
	if err != nil {
		t.Fatalf("a missing remote gh became a transport error: %v", err)
	}
	if snap.ErrCode != "gh_missing" {
		t.Fatalf("error code = %q, want gh_missing", snap.ErrCode)
	}
	if !strings.Contains(snap.Error, "workspace") || strings.Contains(snap.Error, "This Mac") {
		t.Fatalf("error = %q, want the host named and never this Mac", snap.Error)
	}
	if snap.Repo.Remote != "o/repoA" {
		t.Fatalf("repo = %+v, want the inspected checkout", snap.Repo)
	}
}

// TestMobileGitHubSnapshotRemoteGitMissing keeps a bare git the target does
// not have in the result: the probe fails before inspection can mistake the
// empty checkout for a repository without an origin.
func TestMobileGitHubSnapshotRemoteGitMissing(t *testing.T) {
	oldGH, oldGit := hostFindGH, hostFindGit
	hostFindGH = func(string) (string, error) { t.Error("resolved gh locally"); return "", nil }
	hostFindGit = func() (string, error) { t.Error("resolved git locally"); return "", nil }
	t.Cleanup(func() { hostFindGH, hostFindGit = oldGH, oldGit })

	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "workspace", Path: "/work"}}
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + strings.Join(spec.Argv, " ")}
	}}
	exec.errFn = func(spec hc.ExecSpec) error {
		if spec.Argv[0] == "git" {
			return errors.New(`exec: "git": executable file not found in $PATH`)
		}
		return nil
	}
	a.execOverride = exec

	snap, err := appGitHubSnapshot(a, "proj-1", "")
	if err != nil {
		t.Fatalf("a missing remote git became a transport error: %v", err)
	}
	if snap.ErrCode != "git_missing" {
		t.Fatalf("error code = %q, want git_missing", snap.ErrCode)
	}
	if !strings.Contains(snap.Error, "workspace") || strings.Contains(snap.Error, "This Mac") {
		t.Fatalf("error = %q, want the host named and never this Mac", snap.Error)
	}
}

// TestMobileGitHubSnapshotLocalGitMissing makes a missing local git a fatal
// result for both the project root and an explicit repository, never a silent
// no_remote or a transport error.
func TestMobileGitHubSnapshotLocalGitMissing(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, "", nil, errors.New("未找到 git；已搜索：PATH"))
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + strings.Join(spec.Argv, " ")}
	}}
	a.execOverride = exec

	for _, repo := range []string{"", "/work/repoA"} {
		snap, err := appGitHubSnapshot(a, "proj-1", repo)
		if err != nil {
			t.Fatalf("repo %q: %v, want a fatal result", repo, err)
		}
		if snap.ErrCode != "git_missing" {
			t.Fatalf("repo %q error code = %q, want git_missing", repo, snap.ErrCode)
		}
		if !strings.Contains(snap.Error, "主机") || strings.Contains(snap.Error, "This Mac") {
			t.Fatalf("repo %q error = %q, want the host named and never this Mac", repo, snap.Error)
		}
	}
	if len(exec.specs) != 0 {
		t.Fatalf("commands ran without git: %+v", exec.specs)
	}
}

// TestMobileGitHubSnapshotProjectUnreadable distinguishes a project path the
// host cannot enter from a checkout without a GitHub remote.
func TestMobileGitHubSnapshotProjectUnreadable(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case strings.HasSuffix(line, " -C /work --version"):
			return hc.ExecResult{Code: testCode(128), Stderr: "fatal: cannot change to '/work'"}
		case strings.HasPrefix(line, testHostGit+" "):
			return hc.ExecResult{Code: testCode(128), Stderr: "fatal: cannot change to '/work'"}
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
		}
	}}
	a.execOverride = exec

	snap, err := appGitHubSnapshot(a, "proj-1", "")
	if err != nil {
		t.Fatalf("an unreadable project became a transport error: %v", err)
	}
	if snap.ErrCode != "project_missing" {
		t.Fatalf("error code = %q, want project_missing", snap.ErrCode)
	}
	if !strings.Contains(snap.Error, "/work") || !strings.Contains(snap.Error, "主机") ||
		strings.Contains(snap.Error, "This Mac") {
		t.Fatalf("error = %q, want the path and the host named, never this Mac", snap.Error)
	}
}

// TestMobileGitHubSnapshotHostTextNeverNamesThisMac pins the wording of every
// fatal state for a project this process serves: a client must read it as the
// host's problem, never its own machine's.
func TestMobileGitHubSnapshotHostTextNeverNamesThisMac(t *testing.T) {
	t.Run("gh missing", func(t *testing.T) {
		stubHostGitHubTools(t, "", testHostGit, errors.New("未找到 gh"), nil)
		a := remoteGitTestApp(t)
		a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
			line := strings.Join(spec.Argv, " ")
			switch {
			case spec.Argv[0] == "git":
				return execOK(spec.Cwd + "\n")
			case strings.Contains(line, " remote get-url origin"):
				return execOK("git@github.com:o/repoA.git\n")
			case strings.Contains(line, " branch --show-current"):
				return execOK("main\n")
			default:
				return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
			}
		}}
		snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
		if err != nil {
			t.Fatal(err)
		}
		if snap.ErrCode != "gh_missing" || !strings.Contains(snap.Error, "主机") ||
			strings.Contains(snap.Error, "This Mac") {
			t.Fatalf("state = %q %q, want the host named and never this Mac", snap.ErrCode, snap.Error)
		}
	})
	t.Run("not logged in", func(t *testing.T) {
		stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
		a := remoteGitTestApp(t)
		a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
			line := strings.Join(spec.Argv, " ")
			switch {
			case spec.Argv[0] == "git":
				return execOK(spec.Cwd + "\n")
			case strings.Contains(line, " remote get-url origin"):
				return execOK("git@github.com:o/repoA.git\n")
			case strings.Contains(line, " branch --show-current"):
				return execOK("main\n")
			case line == testHostGH+" api user":
				return hc.ExecResult{Code: testCode(1), Stderr: "please run gh auth login"}
			default:
				return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
			}
		}}
		snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
		if err != nil {
			t.Fatal(err)
		}
		if snap.ErrCode != "not_logged_in" || !strings.Contains(snap.Error, "主机") ||
			strings.Contains(snap.Error, "This Mac") {
			t.Fatalf("state = %q %q, want the host named and never this Mac", snap.ErrCode, snap.Error)
		}
	})
	t.Run("no remote", func(t *testing.T) {
		stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
		a := remoteGitTestApp(t)
		a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
			line := strings.Join(spec.Argv, " ")
			switch {
			case strings.HasSuffix(line, " -C /work --version"):
				return execOK("git version 2.50.0\n")
			case spec.Argv[0] == "git":
				return execOK(spec.Cwd + "\n")
			case strings.Contains(line, " remote get-url origin"):
				return hc.ExecResult{Code: testCode(2), Stderr: "error: No such remote 'origin'"}
			case strings.Contains(line, " branch --show-current"):
				return execOK("main\n")
			default:
				return hc.ExecResult{Code: testCode(1), Stderr: "unexpected: " + line}
			}
		}}
		snap, err := appGitHubSnapshot(a, "proj-1", "/work/repoA")
		if err != nil {
			t.Fatal(err)
		}
		if snap.ErrCode != "no_remote" || !strings.Contains(snap.Error, "主机") ||
			strings.Contains(snap.Error, "This Mac") {
			t.Fatalf("state = %q %q, want the host named and never this Mac", snap.ErrCode, snap.Error)
		}
	})
}

// TestMobileGitHubSnapshotSectionErrorsStayIndependent pins the local
// Snapshot contract: a failed checks read still leaves the PR, Actions and
// Issues in place.
func TestMobileGitHubSnapshotSectionErrorsStayIndependent(t *testing.T) {
	stubHostGitHubTools(t, testHostGH, testHostGit, nil, nil)
	a := remoteGitTestApp(t)
	a.execOverride = githubSnapshotExec("checks backend down")

	snap, err := appGitHubSnapshot(a, "proj-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ErrCode != "" || snap.PR == nil {
		t.Fatalf("fatal state = %q pr = %+v", snap.ErrCode, snap.PR)
	}
	if snap.ChecksErr == "" {
		t.Fatal("the failed checks read was not reported")
	}
	if len(snap.Runs) != 1 || len(snap.Issues) != 1 {
		t.Fatalf("runs = %+v issues = %+v, want the other sections filled", snap.Runs, snap.Issues)
	}
}
