package host

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	githubpkg "jijm/internal/github"
)

// fixtureGitHub answers the gh and git commands one snapshot runs, so a
// local and a remote read are fed identical GitHub state.

// testGitHubClientFactory builds the concrete client for host tests.
func testGitHubClientFactory(gitPath string, runner GitHubRunner, timeout time.Duration) GitHubClient {
	if runner == nil {
		runner = githubpkg.ExecRunner{}
	}
	return &githubpkg.Client{GitPath: gitPath, Runner: runner, Timeout: timeout}
}

type fixtureGitHub struct{}

func (fixtureGitHub) Run(_ context.Context, dir string, argv []string) (githubpkg.Result, error) {
	line := strings.Join(argv, " ")
	ok := func(stdout string) (githubpkg.Result, error) {
		return githubpkg.Result{Stdout: stdout}, nil
	}
	isGit := strings.HasSuffix(argv[0], "git")
	switch {
	case isGit && strings.Contains(line, " remote get-url origin"):
		return ok("git@github.com:o/repoA.git\n")
	case isGit && strings.Contains(line, " branch --show-current"):
		return ok("feat/gh\n")
	case strings.HasSuffix(line, " api user"):
		return ok(`{"login":"octocat"}`)
	case strings.Contains(line, " pr list "):
		return ok(`[{"number":12,"title":"Fix the thing","state":"OPEN","isDraft":false,` +
			`"author":{"login":"ada"},"url":"https://github.com/o/repoA/pull/12",` +
			`"updatedAt":"2026-11-13T10:00:00Z","headRefName":"feat/gh","baseRefName":"main",` +
			`"statusCheckRollup":[],"reviewDecision":"REVIEW_REQUIRED"}]`)
	case strings.Contains(line, " pr checks "):
		return ok(`[{"name":"CI","state":"SUCCESS","bucket":"pass","event":"push",` +
			`"workflow":"ci","link":"https://ci.example/1"}]`)
	case strings.Contains(line, " run list "):
		return ok(`[{"databaseId":99,"displayTitle":"Fix the thing","workflowName":"CI",` +
			`"headBranch":"feat/gh","status":"completed","conclusion":"success",` +
			`"event":"push","createdAt":"2026-11-12T09:00:00Z",` +
			`"url":"https://github.com/o/repoA/actions/runs/99"}]`)
	case strings.Contains(line, " issue list "):
		return ok(`[{"number":7,"title":"Crash on empty sync",` +
			`"url":"https://github.com/o/repoA/issues/7","labels":[{"name":"bug"}],` +
			`"comments":3,"updatedAt":"2026-11-11T08:00:00Z"}]`)
	case strings.Contains(line, " api repos/o/repoA/commits/abc1234/pulls"):
		return ok(`[{"number":142,"title":"Fix the thing","state":"open","draft":false,` +
			`"user":{"login":"ada"},"html_url":"https://github.com/o/repoA/pull/142",` +
			`"updated_at":"2026-11-13T10:00:00Z","head":{"ref":"feat/gh"},` +
			`"base":{"ref":"main"},"merged_at":null}]`)
	case strings.Contains(line, " pr view "):
		return ok(`{"number":142,"title":"Fix the thing","state":"OPEN","isDraft":false,` +
			`"author":{"login":"ada"},"url":"https://github.com/o/repoA/pull/142",` +
			`"updatedAt":"2026-11-13T10:00:00Z","headRefName":"feat/gh","baseRefName":"main",` +
			`"reviewDecision":"REVIEW_REQUIRED",` +
			`"statusCheckRollup":[{"name":"CI","state":"SUCCESS","bucket":"pass"}],` +
			`"reviews":[{"author":{"login":"z"},"state":"CHANGES_REQUESTED","body":"fix",` +
			`"submittedAt":"2026-11-13T10:01:00Z"}],` +
			`"comments":[{"author":{"login":"ada"},"body":"done",` +
			`"createdAt":"2026-11-13T10:02:00Z"}]}`)
	}
	return githubpkg.Result{Code: 1, Stderr: "unexpected " + line}, nil
}

// TestLocalAndRemoteGitHubAgree feeds one fixture to both GitHub
// implementations and requires identical snapshots: the panel data comes from
// one mapping, so the transport cannot change what is shown.
func TestLocalAndRemoteGitHubAgree(t *testing.T) {
	ctx := context.Background()
	deps := GitHubDeps{
		Runner:    func(string) GitHubRunner { return fixtureGitHub{} },
		NewClient: testGitHubClientFactory,
		FindGH:    func(string) (string, error) { return "/opt/homebrew/bin/gh", nil },
		FindGit:   func() (string, error) { return "/usr/bin/git", nil },
		Timeout:   time.Second,
	}
	local := NewLocalHost("local", nil, nil, Caps{}).WithGitHub(deps)
	link := &wireLink{local: local, root: "/work/repoA"}
	remote := NewRemoteHost("box", link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ref := ProjectRef{ProjectID: "proj", Cwd: "/work/repoA"}

	localSnap, err := local.GitHub().Snapshot(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	remoteSnap, err := remote.GitHub().Snapshot(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localSnap, remoteSnap) {
		t.Fatalf("snapshot differs:\nlocal  = %+v\nremote = %+v", localSnap, remoteSnap)
	}
	if localSnap.Repo.Path != "/work/repoA" || localSnap.Repo.Remote != "o/repoA" ||
		localSnap.Repo.Branch != "feat/gh" || !localSnap.Repo.HasRemote {
		t.Fatalf("repo = %+v", localSnap.Repo)
	}
	if localSnap.Login != "octocat" || localSnap.PR == nil || localSnap.PR.Number != 12 {
		t.Fatalf("snapshot = %+v", localSnap)
	}
	if len(localSnap.Checks) != 1 || len(localSnap.Runs) != 1 || len(localSnap.Issues) != 1 {
		t.Fatalf("sections = %+v %+v %+v", localSnap.Checks, localSnap.Runs, localSnap.Issues)
	}
	if localSnap.PR.UpdatedAtMS != time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("pr time = %d, want Unix milliseconds", localSnap.PR.UpdatedAtMS)
	}
	if got := link.calls; len(got) != 1 || got[0] != "github.snapshot" {
		t.Fatalf("wire calls = %q", got)
	}
}

// TestRemoteGitHubKeepsHostFatalStates pins the section that a remote panel
// renders specially: a missing gh is the host's state, not a transport error.
func TestRemoteGitHubKeepsHostFatalStates(t *testing.T) {
	ctx := context.Background()
	deps := GitHubDeps{
		Runner:    func(string) GitHubRunner { return fixtureGitHub{} },
		NewClient: testGitHubClientFactory,
		FindGH:    func(string) (string, error) { return "", errMissingGH },
		FindGit:   func() (string, error) { return "/usr/bin/git", nil },
	}
	local := NewLocalHost("local", nil, nil, Caps{}).WithGitHub(deps)
	remote := NewRemoteHost("box", &wireLink{local: local, root: "/work/repoA"}, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ref := ProjectRef{ProjectID: "proj", Cwd: "/work/repoA"}
	res, err := remote.GitHub().Snapshot(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.ErrCode != "gh_missing" || !strings.Contains(res.Error, "主机") {
		t.Fatalf("state = %q %q, want the host's gh_missing", res.ErrCode, res.Error)
	}
}

type missingToolError struct{}

func (missingToolError) Error() string { return "未找到 gh" }

var errMissingGH = missingToolError{}
