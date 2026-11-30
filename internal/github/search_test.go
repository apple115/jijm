package github

import (
	"context"
	"strings"
	"testing"
)

func TestSearchPullRequestsArgsAndParse(t *testing.T) {
	fake := &fakeRunner{answer: func(argv []string) (Result, error) {
		return result(`[{"number":142,"title":"Fix launchd race","state":"OPEN","isDraft":false,
			"author":{"login":"bo"},"url":"https://github.com/o/r/pull/142",
			"updatedAt":"2026-11-30T12:00:00Z","headRefName":"feat/race",
			"baseRefName":"master","reviewDecision":"REVIEW_REQUIRED"}]`), nil
	}}
	client := &Client{GHPath: "gh", Runner: fake}
	remote, _ := ParseRemote("https://github.com/o/r.git")

	prs, err := client.SearchPullRequests(context.Background(), "/work", remote, PullRequestQuery{
		Scope: PullRequestReviewRequested, State: PullRequestStateOpen, Limit: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 1 {
		t.Fatalf("prs = %+v", prs)
	}
	if prs[0].Number != 142 || prs[0].ReviewDecision != "REVIEW_REQUIRED" || prs[0].HeadRefName != "feat/race" {
		t.Fatalf("pr = %+v", prs[0])
	}
	line := strings.Join(fake.calls[0], " ")
	for _, want := range []string{
		"pr list", "--repo o/r", "--state open", "--limit 5",
		"--search review-requested:@me", "reviewDecision",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("argv %q missing %q", line, want)
		}
	}
}

func TestSearchPullRequestsAuthoredAndAll(t *testing.T) {
	fake := &fakeRunner{answer: func(argv []string) (Result, error) { return result("[]"), nil }}
	client := &Client{GHPath: "gh", Runner: fake}
	remote, _ := ParseRemote("https://github.com/o/r.git")

	if _, err := client.SearchPullRequests(context.Background(), "/work", remote, PullRequestQuery{
		Scope: PullRequestAuthored, State: PullRequestStateAll,
	}); err != nil {
		t.Fatal(err)
	}
	line := strings.Join(fake.calls[0], " ")
	if !strings.Contains(line, "--author @me") || !strings.Contains(line, "--state all") {
		t.Fatalf("argv = %q", line)
	}
	if !strings.Contains(line, "--limit 30") {
		t.Fatalf("argv = %q, want the default limit", line)
	}
}

func TestPullRequestChecksArgs(t *testing.T) {
	fake := &fakeRunner{answer: func(argv []string) (Result, error) {
		return result(`[{"name":"build","state":"SUCCESS","bucket":"pass"}]`), nil
	}}
	client := &Client{GHPath: "gh", Runner: fake}
	remote, _ := ParseRemote("https://github.com/o/r.git")

	checks, err := client.PullRequestChecks(context.Background(), "/work", remote, 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || checks[0].Name != "build" || checks[0].Bucket != "pass" {
		t.Fatalf("checks = %+v", checks)
	}
	if line := strings.Join(fake.calls[0], " "); !strings.Contains(line, "pr checks 42") {
		t.Fatalf("argv = %q", line)
	}
}

func TestPullRequestForCommitParse(t *testing.T) {
	fake := &fakeRunner{answer: func(argv []string) (Result, error) {
		return result(`[{"number":142,"title":"Fix launchd race","state":"open","draft":false,
			"user":{"login":"bo"},"html_url":"https://github.com/o/r/pull/142",
			"updated_at":"2026-11-30T12:00:00Z","head":{"ref":"feat/race"},
			"base":{"ref":"master"},"merged_at":null}]`), nil
	}}
	client := &Client{GHPath: "gh", Runner: fake}
	remote, _ := ParseRemote("https://github.com/o/r.git")

	pr, err := client.PullRequestForCommit(context.Background(), "/work", remote, "abc1234")
	if err != nil {
		t.Fatal(err)
	}
	if pr == nil || pr.Number != 142 || pr.State != "OPEN" || pr.Author != "bo" || pr.BaseRefName != "master" {
		t.Fatalf("pr = %+v", pr)
	}
	if line := strings.Join(fake.calls[0], " "); !strings.Contains(line, "api repos/o/r/commits/abc1234/pulls") {
		t.Fatalf("argv = %q", line)
	}
}

func TestPullRequestForCommitMerged(t *testing.T) {
	fake := &fakeRunner{answer: func(argv []string) (Result, error) {
		return result(`[{"number":142,"title":"Fix launchd race","state":"closed","draft":false,
			"user":{"login":"bo"},"html_url":"https://github.com/o/r/pull/142",
			"updated_at":"2026-11-30T12:00:00Z","head":{"ref":"feat/race"},
			"base":{"ref":"master"},"merged_at":"2026-11-30T12:05:00Z"}]`), nil
	}}
	client := &Client{GHPath: "gh", Runner: fake}
	remote, _ := ParseRemote("https://github.com/o/r.git")

	pr, err := client.PullRequestForCommit(context.Background(), "/work", remote, "abc1234")
	if err != nil {
		t.Fatal(err)
	}
	if pr == nil || pr.State != "MERGED" {
		t.Fatalf("pr = %+v", pr)
	}
}

func TestPullRequestActivityParse(t *testing.T) {
	fake := &fakeRunner{answer: func(argv []string) (Result, error) {
		return result(`{"number":142,"title":"Fix launchd race","state":"OPEN","isDraft":false,
			"author":{"login":"bo"},"url":"https://github.com/o/r/pull/142",
			"updatedAt":"2026-11-30T12:00:00Z","headRefName":"feat/race","baseRefName":"master",
			"reviewDecision":"REVIEW_REQUIRED",
			"statusCheckRollup":[{"name":"build","state":"SUCCESS","bucket":"pass"}],
			"reviews":[{"author":{"login":"z"},"state":"CHANGES_REQUESTED","body":"fix it","submittedAt":"2026-11-30T12:01:00Z"}],
			"comments":[{"author":{"login":"bo"},"body":"done","createdAt":"2026-11-30T12:02:00Z"}]}`), nil
	}}
	client := &Client{GHPath: "gh", Runner: fake}
	remote, _ := ParseRemote("https://github.com/o/r.git")

	activity, err := client.PullRequestActivity(context.Background(), "/work", remote, 142)
	if err != nil {
		t.Fatal(err)
	}
	if activity.PR.Number != 142 || activity.PR.Title != "Fix launchd race" || activity.PR.ReviewDecision != "REVIEW_REQUIRED" {
		t.Fatalf("pr = %+v", activity.PR)
	}
	if len(activity.Checks) != 1 || activity.Checks[0].Name != "build" {
		t.Fatalf("checks = %+v", activity.Checks)
	}
	if len(activity.Reviews) != 1 || activity.Reviews[0].Author != "z" || activity.Reviews[0].State != "CHANGES_REQUESTED" {
		t.Fatalf("reviews = %+v", activity.Reviews)
	}
	if len(activity.Comments) != 1 || activity.Comments[0].Body != "done" {
		t.Fatalf("comments = %+v", activity.Comments)
	}
	if line := strings.Join(fake.calls[0], " "); !strings.Contains(line, "pr view 142") {
		t.Fatalf("argv = %q", line)
	}
}

func TestPullRequestForCommitRejectsNonHex(t *testing.T) {
	fake := &fakeRunner{answer: func(argv []string) (Result, error) { return result("[]"), nil }}
	client := &Client{GHPath: "gh", Runner: fake}
	remote, _ := ParseRemote("https://github.com/o/r.git")

	if _, err := client.PullRequestForCommit(context.Background(), "/work", remote, "abc/../x"); err == nil {
		t.Fatal("non-hex hash was sent to gh")
	}
	if len(fake.calls) != 0 {
		t.Fatalf("gh was called with %v", fake.calls)
	}
}
