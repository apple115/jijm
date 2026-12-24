package host

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func githubExtrasDeps() GitHubDeps {
	return GitHubDeps{
		Runner:    func(string) GitHubRunner { return fixtureGitHub{} },
		NewClient: testGitHubClientFactory,
		FindGH:    func(string) (string, error) { return "/opt/homebrew/bin/gh", nil },
		FindGit:   func() (string, error) { return "/usr/bin/git", nil },
		Timeout:   time.Second,
	}
}

func TestLocalAndRemoteGitHubExtrasAgree(t *testing.T) {
	ctx := context.Background()
	local := NewLocalHost("local", nil, nil, Caps{}).WithGitHub(githubExtrasDeps())
	link := &wireLink{local: local, root: "/work/repoA"}
	remote := NewRemoteHost("box", link, Caps{Version: HostGitHubSearchAPIVersion, Domains: DomainsAll})
	ref := ProjectRef{ProjectID: "proj", Cwd: "/work/repoA"}
	query := PullRequestQuery{Scope: "review_requested", State: "open", Limit: 5}

	localPRs, err := local.GitHub().SearchPullRequests(ctx, ref, "", query)
	if err != nil {
		t.Fatal(err)
	}
	remotePRs, err := remote.GitHub().SearchPullRequests(ctx, ref, "", query)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localPRs, remotePRs) {
		t.Fatalf("prs differ:\nlocal  = %+v\nremote = %+v", localPRs, remotePRs)
	}
	if len(localPRs) != 1 || localPRs[0].ReviewDecision != "REVIEW_REQUIRED" || !localPRs[0].ReviewRequested {
		t.Fatalf("prs = %+v", localPRs)
	}

	localChecks, err := local.GitHub().PullRequestChecks(ctx, ref, "", 142)
	if err != nil {
		t.Fatal(err)
	}
	remoteChecks, err := remote.GitHub().PullRequestChecks(ctx, ref, "", 142)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localChecks, remoteChecks) || len(localChecks) != 1 || localChecks[0].Name != "CI" {
		t.Fatalf("checks differ: %+v %+v", localChecks, remoteChecks)
	}

	localPR, err := local.GitHub().PullRequestForCommit(ctx, ref, "", "abc1234")
	if err != nil {
		t.Fatal(err)
	}
	remotePR, err := remote.GitHub().PullRequestForCommit(ctx, ref, "", "abc1234")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localPR, remotePR) || localPR == nil || localPR.Number != 142 {
		t.Fatalf("commit pr differs: %+v %+v", localPR, remotePR)
	}

	localActivity, err := local.GitHub().PullRequestActivity(ctx, ref, "", 142)
	if err != nil {
		t.Fatal(err)
	}
	remoteActivity, err := remote.GitHub().PullRequestActivity(ctx, ref, "", 142)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localActivity, remoteActivity) {
		t.Fatalf("activity differs:\nlocal  = %+v\nremote = %+v", localActivity, remoteActivity)
	}
	if len(localActivity.Reviews) != 1 || localActivity.Reviews[0].Author != "z" ||
		len(localActivity.Comments) != 1 || localActivity.Comments[0].Body != "done" {
		t.Fatalf("activity = %+v", localActivity)
	}

	wantCalls := []string{"github.prs", "github.checks", "github.prCommit", "github.prActivity"}
	if !reflect.DeepEqual(link.calls, wantCalls) {
		t.Fatalf("wire calls = %v, want %v", link.calls, wantCalls)
	}
}

func TestRemoteGitHubExtrasRefusesOldHost(t *testing.T) {
	link := &parityLink{}
	old := NewRemoteHost("box", link, Caps{Version: HostGitHubSearchAPIVersion - 1, Domains: DomainsAll})
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "proj"}

	if _, err := old.GitHub().SearchPullRequests(ctx, ref, "", PullRequestQuery{Scope: "authored"}); !errors.Is(err, ErrOutdated) {
		t.Fatalf("search on old host = %v", err)
	}
	if _, err := old.GitHub().PullRequestChecks(ctx, ref, "", 1); !errors.Is(err, ErrOutdated) {
		t.Fatalf("checks on old host = %v", err)
	}
	if _, err := old.GitHub().PullRequestForCommit(ctx, ref, "", "abc1234"); !errors.Is(err, ErrOutdated) {
		t.Fatalf("commit on old host = %v", err)
	}
	if _, err := old.GitHub().PullRequestActivity(ctx, ref, "", 1); !errors.Is(err, ErrOutdated) {
		t.Fatalf("activity on old host = %v", err)
	}
	if len(link.calls) != 0 {
		t.Fatalf("old host was probed with %v", link.calls)
	}
}

func TestLocalGitHubExtrasReportsHostStates(t *testing.T) {
	deps := GitHubDeps{
		Runner:    func(string) GitHubRunner { return fixtureGitHub{} },
		NewClient: testGitHubClientFactory,
		FindGH:    func(string) (string, error) { return "", errMissingGH },
		FindGit:   func() (string, error) { return "/usr/bin/git", nil },
		Timeout:   time.Second,
	}
	local := NewLocalHost("local", nil, nil, Caps{}).WithGitHub(deps)
	_, err := local.GitHub().SearchPullRequests(context.Background(),
		ProjectRef{ProjectID: "proj", Cwd: "/work/repoA"}, "", PullRequestQuery{Scope: "authored"})
	var coded interface{ ErrorCode() string }
	if !errors.As(err, &coded) || coded.ErrorCode() != "gh_missing" {
		t.Fatalf("err = %v, want a gh_missing code", err)
	}
}

func TestLocalGitHubSharedResolutionStates(t *testing.T) {
	deps := GitHubDeps{
		Runner:    func(string) GitHubRunner { return fixtureGitHub{} },
		NewClient: testGitHubClientFactory,
		FindGH:    func(string) (string, error) { return "", errMissingGH },
		FindGit:   func() (string, error) { return "/usr/bin/git", nil },
		Timeout:   time.Second,
	}
	local := NewLocalHost("local", nil, nil, Caps{}).WithGitHub(deps)
	ctx := context.Background()
	ref := ProjectRef{ProjectID: "proj", Cwd: "/work/repoA"}

	snap, err := local.GitHub().Snapshot(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = local.GitHub().SearchPullRequests(ctx, ref, "", PullRequestQuery{Scope: "authored"})
	var coded interface{ ErrorCode() string }
	if !errors.As(err, &coded) {
		t.Fatalf("err = %v, want a coded error", err)
	}
	if snap.ErrCode != "gh_missing" || coded.ErrorCode() != snap.ErrCode || err.Error() != snap.Error {
		t.Fatalf("snapshot state %q %q vs extras %q %q", snap.ErrCode, snap.Error, coded.ErrorCode(), err.Error())
	}
}
