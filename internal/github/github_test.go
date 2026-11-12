package github

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeRunner answers commands by their joined argv. A result with Err is
// returned as a runner error; a nil result means the command is unexpected.
type fakeRunner struct {
	calls  [][]string
	answer func(argv []string) (Result, error)
}

func (f *fakeRunner) Run(_ context.Context, _ string, argv []string) (Result, error) {
	cp := append([]string(nil), argv...)
	f.calls = append(f.calls, cp)
	if f.answer == nil {
		return Result{}, errors.New("unexpected command: " + strings.Join(argv, " "))
	}
	return f.answer(argv)
}

func result(stdout string) Result { return Result{Stdout: stdout} }

func failure(code int, stderr string) Result {
	return Result{Stderr: stderr, Code: code}
}

func TestFindGHConfiguredWins(t *testing.T) {
	configured := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(configured, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldExists, oldLook, oldHome := ghFileExists, ghLookPath, ghUserHomeDir
	t.Cleanup(func() { ghFileExists, ghLookPath, ghUserHomeDir = oldExists, oldLook, oldHome })
	ghFileExists = func(p string) bool { return p == configured }
	ghLookPath = func(string) (string, error) { return "/from/PATH/gh", nil }
	ghUserHomeDir = func() (string, error) { return "/home/dev", nil }

	got, err := FindGH(configured)
	if err != nil {
		t.Fatal(err)
	}
	if got != configured {
		t.Fatalf("path = %q", got)
	}
}

func TestFindGHFallsBackFromPATHToFinderDirectories(t *testing.T) {
	want := "/opt/homebrew/bin/gh"
	oldExists, oldLook, oldHome := ghFileExists, ghLookPath, ghUserHomeDir
	t.Cleanup(func() { ghFileExists, ghLookPath, ghUserHomeDir = oldExists, oldLook, oldHome })
	ghFileExists = func(p string) bool { return p == want }
	ghLookPath = func(string) (string, error) { return "", errors.New("not on PATH") }
	ghUserHomeDir = func() (string, error) { return "/home/dev", nil }

	got, err := FindGH("")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
}

func TestFindGHNamesEverySearchedLocation(t *testing.T) {
	oldExists, oldLook, oldHome := ghFileExists, ghLookPath, ghUserHomeDir
	t.Cleanup(func() { ghFileExists, ghLookPath, ghUserHomeDir = oldExists, oldLook, oldHome })
	ghFileExists = func(string) bool { return false }
	ghLookPath = func(string) (string, error) { return "", errors.New("not on PATH") }
	ghUserHomeDir = func() (string, error) { return "/home/dev", nil }

	_, err := FindGH("")
	if err == nil {
		t.Fatal("a missing gh must be an error")
	}
	for _, want := range []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh", "/home/dev/.local/bin/gh", "/home/dev/bin/gh", "/usr/bin/gh"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
}

func TestParseRemoteAcceptsGitHubForms(t *testing.T) {
	cases := []struct {
		raw         string
		owner, repo string
	}{
		{"https://github.com/apple115/jijm.git", "apple115", "jijm"},
		{"https://github.com/apple115/jijm", "apple115", "jijm"},
		{"git@github.com:apple115/jijm.git", "apple115", "jijm"},
		{"ssh://git@ssh.github.com:443/apple115/jijm.git", "apple115", "jijm"},
		{"https://github.com/apple115/jijm.git/", "apple115", "jijm"},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, ok := ParseRemote(tc.raw)
			if !ok {
				t.Fatalf("ParseRemote(%q) = false", tc.raw)
			}
			if got.Owner != tc.owner || got.Name != tc.repo || got.String() != tc.owner+"/"+tc.repo {
				t.Fatalf("remote = %+v", got)
			}
		})
	}

	for _, raw := range []string{
		"",
		"https://gitlab.com/apple115/jijm.git",
		"git@github.com:apple115",
		"ssh://git@example.com:22/apple115/jijm.git",
		"https://github.com/apple115/jijm/extra",
	} {
		if got, ok := ParseRemote(raw); ok {
			t.Errorf("ParseRemote(%q) = %+v, want false", raw, got)
		}
	}
}

func TestDiscoverReposReadsRemotesAndBranches(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "alpha", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "beta"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A .git file is a worktree or submodule checkout, still a repository.
	if err := os.WriteFile(filepath.Join(root, "beta", ".git"), []byte("gitdir: ../git/beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "not-a-repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &fakeRunner{answer: func(argv []string) (Result, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "alpha") && strings.Contains(joined, "remote get-url origin"):
			return result("https://github.com/apple115/alpha.git\n"), nil
		case strings.Contains(joined, "beta") && strings.Contains(joined, "remote get-url origin"):
			return failure(1, "no origin"), nil
		case strings.Contains(joined, "alpha") && strings.Contains(joined, "branch --show-current"):
			return result("feat/a\n"), nil
		case strings.Contains(joined, "beta") && strings.Contains(joined, "branch --show-current"):
			return result("main\n"), nil
		default:
			return Result{}, errors.New("unexpected " + joined)
		}
	}}

	repos, err := DiscoverRepos(context.Background(), &Client{GitPath: "/usr/bin/git", Runner: runner}, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 2 {
		t.Fatalf("repos = %+v", repos)
	}
	if repos[0].Name != "alpha" || repos[0].Remote.Owner != "apple115" ||
		repos[0].Remote.Name != "alpha" || repos[0].Branch != "feat/a" || !repos[0].HasRemote {
		t.Fatalf("alpha = %+v", repos[0])
	}
	if repos[1].Name != "beta" || repos[1].HasRemote || repos[1].Remote != (Remote{}) ||
		repos[1].Branch != "main" {
		t.Fatalf("beta = %+v", repos[1])
	}
}

func TestGroupReposSeparatesGitHubFromOnlyLocal(t *testing.T) {
	repos := []Repo{
		{Name: "local", Path: "/w/local"},
		{Name: "remote", Path: "/w/remote", HasRemote: true, Remote: Remote{Owner: "o", Name: "remote"}},
		{Name: "other", Path: "/w/other", HasRemote: true, Remote: Remote{Owner: "o", Name: "other"}},
	}
	remote, local := GroupRepos(repos)
	if len(remote) != 2 || len(local) != 1 {
		t.Fatalf("remote=%+v local=%+v", remote, local)
	}
	if remote[0].Name != "other" || remote[1].Name != "remote" || local[0].Name != "local" {
		t.Fatalf("grouping = %+v / %+v", remote, local)
	}
}

func TestParsePullRequestsMapsAuthorStateAndRollup(t *testing.T) {
	raw := `[{
		"number": 128,
		"title": "feat: local-first sync",
		"state": "OPEN",
		"isDraft": false,
		"author": {"login": "apple115"},
		"url": "https://github.com/apple115/jijm/pull/128",
		"updatedAt": "2026-11-11T10:00:00Z",
		"headRefName": "feat/local-first-sync",
		"baseRefName": "master",
		"statusCheckRollup": [
			{"__typename":"CheckRun","name":"CI","status":"COMPLETED","conclusion":"SUCCESS","workflowName":"CI","detailsUrl":"https://github.com/check/1"},
			{"__typename":"StatusContext","context":"Preview","state":"PENDING","targetUrl":"https://github.com/check/2"}
		]
	}]`
	prs, err := ParsePullRequests([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 1 {
		t.Fatalf("prs = %+v", prs)
	}
	pr := prs[0]
	if pr.Number != 128 || pr.Title != "feat: local-first sync" || pr.State != "OPEN" ||
		pr.Author != "apple115" || pr.HeadRefName != "feat/local-first-sync" ||
		pr.BaseRefName != "master" || pr.URL == "" || pr.IsDraft {
		t.Fatalf("pr = %+v", pr)
	}
	if !pr.UpdatedAt.Equal(time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("updated = %v", pr.UpdatedAt)
	}
	if len(pr.Checks) != 2 {
		t.Fatalf("checks = %+v", pr.Checks)
	}
	if pr.Checks[0].Name != "CI" || pr.Checks[0].State != "SUCCESS" || pr.Checks[0].Workflow != "CI" {
		t.Fatalf("check 0 = %+v", pr.Checks[0])
	}
	if pr.Checks[1].Name != "Preview" || pr.Checks[1].State != "PENDING" {
		t.Fatalf("check 1 = %+v", pr.Checks[1])
	}
}

func TestParseChecksMapsBucketEventAndLink(t *testing.T) {
	raw := `[
		{"name":"CI","state":"SUCCESS","bucket":"pass","event":"push","workflow":"CI","link":"https://github.com/check/1"},
		{"name":"Preview","state":"FAILURE","bucket":"fail","event":"workflow_dispatch","workflow":"Preview","link":"https://github.com/check/2"}
	]`
	checks, err := ParseChecks([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 2 {
		t.Fatalf("checks = %+v", checks)
	}
	if checks[0].Name != "CI" || checks[0].Bucket != "pass" || checks[0].Event != "push" ||
		checks[0].Workflow != "CI" || checks[0].Link == "" {
		t.Fatalf("check 0 = %+v", checks[0])
	}
	if checks[1].State != "FAILURE" || checks[1].Bucket != "fail" || checks[1].Event != "workflow_dispatch" {
		t.Fatalf("check 1 = %+v", checks[1])
	}
}

func TestParseRunsAndIssues(t *testing.T) {
	runsRaw := `[{
		"databaseId": 42,
		"name": "CI",
		"workflowName": "CI",
		"displayTitle": "fix: sync",
		"headBranch": "feat/sync",
		"status": "completed",
		"conclusion": "success",
		"createdAt": "2026-11-11T09:00:00Z",
		"url": "https://github.com/apple115/jijm/actions/runs/42"
	}]`
	runs, err := ParseRuns([]byte(runsRaw))
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != 42 || runs[0].Name != "CI" ||
		runs[0].DisplayTitle != "fix: sync" || runs[0].Branch != "feat/sync" ||
		runs[0].Status != "completed" || runs[0].Conclusion != "success" ||
		runs[0].URL == "" || runs[0].CreatedAt.IsZero() {
		t.Fatalf("runs = %+v", runs)
	}

	issuesRaw := `[{
		"number": 7,
		"title": "Crash on empty sync",
		"url": "https://github.com/apple115/jijm/issues/7",
		"labels": [{"name":"bug","color":"d73a4a"},{"name":"sync","color":"0e8a16"}],
		"comments": [{"body":"one"},{"body":"two"},{"body":"three"}],
		"updatedAt": "2026-11-10T08:00:00Z"
	}]`
	issues, err := ParseIssues([]byte(issuesRaw))
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].Number != 7 ||
		issues[0].Title != "Crash on empty sync" || issues[0].Comments != 3 ||
		!reflect.DeepEqual(issues[0].Labels, []string{"bug", "sync"}) {
		t.Fatalf("issues = %+v", issues)
	}
}

func TestParseLogin(t *testing.T) {
	login, err := ParseLogin([]byte(`{"login":"octocat","id":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if login != "octocat" {
		t.Fatalf("login = %q", login)
	}
	if _, err := ParseLogin([]byte(`{`)); err == nil {
		t.Fatal("bad JSON must fail")
	}
}

func TestSnapshotLoadsLoginPRChecksRunsAndIssues(t *testing.T) {
	runner := &fakeRunner{answer: func(argv []string) (Result, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "api user"):
			return result(`{"login":"apple115"}`), nil
		case strings.Contains(joined, "pr list"):
			return result(`[{"number":128,"title":"feat","state":"OPEN","author":{"login":"apple115"},"url":"https://github.com/o/r/pull/128","headRefName":"feat/sync","baseRefName":"master","updatedAt":"2026-11-11T10:00:00Z"}]`), nil
		case strings.Contains(joined, "pr checks"):
			return result(`[{"name":"CI","state":"SUCCESS","bucket":"pass","event":"push","workflow":"CI","link":"https://github.com/check/1"}]`), nil
		case strings.Contains(joined, "run list"):
			return result(`[{"databaseId":42,"name":"CI","workflowName":"CI","displayTitle":"fix","headBranch":"feat/sync","status":"completed","conclusion":"success","createdAt":"2026-11-11T09:00:00Z","url":"https://github.com/o/r/actions/runs/42"}]`), nil
		case strings.Contains(joined, "issue list"):
			return result(`[{"number":7,"title":"Crash","url":"https://github.com/o/r/issues/7","labels":[{"name":"bug"}],"comments":[],"updatedAt":"2026-11-10T08:00:00Z"}]`), nil
		default:
			return Result{}, errors.New("unexpected " + joined)
		}
	}}
	client := &Client{GHPath: "/opt/homebrew/bin/gh", GitPath: "/usr/bin/git", Runner: runner, Timeout: time.Second}
	snap, err := client.Snapshot(context.Background(), "/w/r", Remote{Owner: "o", Name: "r"}, "feat/sync")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Login != "apple115" || snap.PR == nil || snap.PR.Number != 128 ||
		len(snap.Checks) != 1 || snap.Checks[0].Branch != "feat/sync" ||
		len(snap.Runs) != 1 || len(snap.Issues) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.ChecksErr != "" || snap.RunsErr != "" || snap.IssuesErr != "" {
		t.Fatalf("section errors = %+v", snap)
	}
	for _, call := range runner.calls {
		if call[0] != client.GHPath {
			t.Fatalf("command escaped gh: %q", call)
		}
	}
}

func TestSnapshotDetectsAnUnpushedBranch(t *testing.T) {
	runner := &fakeRunner{answer: func(argv []string) (Result, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "api user"):
			return result(`{"login":"apple115"}`), nil
		case strings.Contains(joined, "pr list"):
			return result(`[]`), nil
		case strings.Contains(joined, "ls-remote"):
			return failure(2, ""), nil
		case strings.Contains(joined, "run list"), strings.Contains(joined, "issue list"):
			return result(`[]`), nil
		default:
			return Result{}, errors.New("unexpected " + joined)
		}
	}}
	client := &Client{GHPath: "/gh", GitPath: "/git", Runner: runner, Timeout: time.Second}
	snap, err := client.Snapshot(context.Background(), "/w/r", Remote{Owner: "o", Name: "r"}, "feat/sync")
	if err != nil {
		t.Fatal(err)
	}
	if snap.PR != nil || !snap.PushChecked || snap.BranchPushed || snap.PushErr != "" {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestSnapshotReportsNotLoggedIn(t *testing.T) {
	runner := &fakeRunner{answer: func(argv []string) (Result, error) {
		if strings.Contains(strings.Join(argv, " "), "api user") {
			return failure(1, "To get started with GitHub CLI, please run: gh auth login"), nil
		}
		return Result{}, errors.New("must not run another command")
	}}
	client := &Client{GHPath: "/gh", Runner: runner, Timeout: time.Second}
	_, err := client.Snapshot(context.Background(), "/w/r", Remote{Owner: "o", Name: "r"}, "main")
	if !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("err = %v, want ErrNotLoggedIn", err)
	}
	if !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("err = %q", err)
	}
}

func TestSnapshotKeepsOtherSectionsWhenOneFails(t *testing.T) {
	runner := &fakeRunner{answer: func(argv []string) (Result, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "api user"):
			return result(`{"login":"apple115"}`), nil
		case strings.Contains(joined, "pr list"):
			return result(`[]`), nil
		case strings.Contains(joined, "ls-remote"):
			return result("abc\trefs/heads/main\n"), nil
		case strings.Contains(joined, "run list"):
			return failure(1, "network down"), nil
		case strings.Contains(joined, "issue list"):
			return result(`[]`), nil
		default:
			return Result{}, errors.New("unexpected " + joined)
		}
	}}
	client := &Client{GHPath: "/gh", GitPath: "/git", Runner: runner, Timeout: time.Second}
	snap, err := client.Snapshot(context.Background(), "/w/r", Remote{Owner: "o", Name: "r"}, "main")
	if err != nil {
		t.Fatal(err)
	}
	if !snap.PushChecked || !snap.BranchPushed || snap.RunsErr == "" || len(snap.Runs) != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestJSONHelpersRejectBadInput(t *testing.T) {
	if _, err := ParsePullRequests([]byte(`{`)); err == nil {
		t.Fatal("bad PR JSON must fail")
	}
	if _, err := ParseChecks([]byte(`{`)); err == nil {
		t.Fatal("bad checks JSON must fail")
	}
	if _, err := ParseRuns([]byte(`{`)); err == nil {
		t.Fatal("bad runs JSON must fail")
	}
	if _, err := ParseIssues([]byte(`{`)); err == nil {
		t.Fatal("bad issues JSON must fail")
	}
}

func TestExecRunnerPassesArgvWithoutAShell(t *testing.T) {
	if _, err := os.Stat("/bin/echo"); err != nil {
		t.Skip("/bin/echo is not available")
	}
	runner := ExecRunner{}
	res, err := runner.Run(context.Background(), t.TempDir(), []string{"/bin/echo", "a b; echo hacked"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Stdout) != "a b; echo hacked" || res.Code != 0 {
		t.Fatalf("stdout = %q code = %d", res.Stdout, res.Code)
	}
	if got := json.Valid([]byte(`[]`)); !got {
		t.Fatal("sanity")
	}
}

func TestSnapshotAcceptsPendingChecksAndNoChecks(t *testing.T) {
	t.Run("pending", func(t *testing.T) {
		runner := &fakeRunner{answer: func(argv []string) (Result, error) {
			joined := strings.Join(argv, " ")
			switch {
			case strings.Contains(joined, "api user"):
				return result(`{"login":"dev"}`), nil
			case strings.Contains(joined, "pr list"):
				return result(`[{"number":7,"title":"pending","state":"OPEN","headRefName":"feat","url":"https://github.com/o/r/pull/7"}]`), nil
			case strings.Contains(joined, "pr checks"):
				return Result{Stdout: `[{"name":"CI","state":"PENDING","bucket":"pending","event":"push","workflow":"CI"}]`, Code: 8}, nil
			case strings.Contains(joined, "run list"), strings.Contains(joined, "issue list"):
				return result(`[]`), nil
			default:
				return Result{}, errors.New("unexpected " + joined)
			}
		}}
		client := &Client{GHPath: "/gh", Runner: runner, Timeout: time.Second}
		snap, err := client.Snapshot(context.Background(), "/w/r", Remote{Owner: "o", Name: "r"}, "feat")
		if err != nil {
			t.Fatal(err)
		}
		if snap.ChecksErr != "" || len(snap.Checks) != 1 ||
			snap.Checks[0].Bucket != "pending" || snap.Checks[0].Event != "push" {
			t.Fatalf("snapshot = %+v", snap)
		}
	})

	t.Run("none", func(t *testing.T) {
		runner := &fakeRunner{answer: func(argv []string) (Result, error) {
			joined := strings.Join(argv, " ")
			switch {
			case strings.Contains(joined, "api user"):
				return result(`{"login":"dev"}`), nil
			case strings.Contains(joined, "pr list"):
				return result(`[{"number":7,"title":"bare","state":"OPEN","headRefName":"feat","url":"https://github.com/o/r/pull/7"}]`), nil
			case strings.Contains(joined, "pr checks"):
				return Result{Stderr: "no checks reported on the 'feat' branch", Code: 1}, nil
			case strings.Contains(joined, "run list"), strings.Contains(joined, "issue list"):
				return result(`[]`), nil
			default:
				return Result{}, errors.New("unexpected " + joined)
			}
		}}
		client := &Client{GHPath: "/gh", Runner: runner, Timeout: time.Second}
		snap, err := client.Snapshot(context.Background(), "/w/r", Remote{Owner: "o", Name: "r"}, "feat")
		if err != nil {
			t.Fatal(err)
		}
		if snap.ChecksErr != "" || len(snap.Checks) != 0 {
			t.Fatalf("snapshot = %+v", snap)
		}
	})
}

func TestDiscoverReposFollowsASymlinkedCheckout(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	if err := os.Mkdir(filepath.Join(target, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	runner := &fakeRunner{answer: func(argv []string) (Result, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "remote get-url origin"):
			return result("git@github.com:o/linked.git\n"), nil
		case strings.Contains(joined, "branch --show-current"):
			return result("main\n"), nil
		default:
			return Result{}, errors.New("unexpected " + joined)
		}
	}}
	repos, err := DiscoverRepos(context.Background(), &Client{GitPath: "/git", Runner: runner}, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].Name != "linked" || repos[0].Branch != "main" ||
		repos[0].Remote.String() != "o/linked" {
		t.Fatalf("repos = %+v", repos)
	}
}
